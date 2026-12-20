package coordinator

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
)

// Match the last DepotInfo published for an attempt. StartUp completion
// gives us a head start before MaaCore navigates away from the home screen.
func depotCaptureTrigger(req domain.ExecutionRequest) func(domain.StepEvent) bool {
	steps := req.Compiled.Steps
	if req.BundleID != "sim" && !req.DryRunOnly {
		for i := len(steps) - 1; i >= 0; i-- {
			if steps[i].MAAType != "Depot" {
				continue
			}
			kind := domain.StepEventStart
			if i > 0 && steps[i-1].MAAType == "StartUp" {
				i--
				kind = domain.StepEventCompleted
			}
			step := steps[i]
			return func(e domain.StepEvent) bool {
				return e.Kind == kind && e.Ordinal == step.Ordinal && e.TaskType == step.MAAType
			}
		}
	}
	return nil
}

// Unlink the screenshot before decoding. The open descriptor remains
// readable on Linux, and cleanup also covers partial captures and timeout.
func depotFrame(ctx context.Context, dev domain.DeviceAdapter, dir string) *os.File {
	if ctx.Err() != nil {
		return nil
	}
	f, err := os.CreateTemp(dir, ".depot-*.png")
	if err != nil {
		return nil
	}
	defer os.Remove(f.Name())
	if dev.CaptureScreenshot(ctx, f.Name()) != nil || ctx.Err() != nil {
		f.Close()
		return nil
	}
	return f
}

func captureDepotHUD(ctx context.Context, dev domain.DeviceAdapter, dir string) map[string]int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	f := depotFrame(ctx, dev, dir)
	if f == nil {
		return nil
	}
	defer f.Close()
	return maa.ReadHUDCurrencies(f)
}

func saveDepotCounts(dir string, values map[string]int) {
	if len(values) == 0 {
		return
	}
	data, err := json.Marshal(values)
	if err == nil {
		_ = os.WriteFile(filepath.Join(dir, maa.HUDArtifact), data, 0600)
	}
}

func capturePermits(ctx context.Context, dev domain.DeviceAdapter, executor domain.MAAExecutor, dir string, counts map[string]int) int {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resources, ok := executor.(interface {
		ResourceDir(context.Context) (string, error)
	})
	if !ok || ctx.Err() != nil {
		return 0
	}
	root, err := resources.ResourceDir(ctx)
	if err != nil {
		return 0
	}
	scanner := maa.NewPermitScanner(root)
	if scanner == nil {
		return 0
	}
	for page := 0; ; page++ {
		f := depotFrame(ctx, dev, dir)
		if f == nil {
			return 0
		}
		width, more := scanner.Scan(f, counts)
		f.Close()
		if !more || page == 3 {
			return width
		}
		if ctx.Err() != nil {
			return 0
		}
		// Leave overlap for partially visible columns and allow the list
		// to settle before sampling its new position.
		y := 340 * width / 1280
		if dev.Swipe(ctx, 1100*width/1280, y, 220*width/1280, y, 230) != nil {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Match the API's stream precedence. The CLI has closed both files by
// the time we inspect them, so only a completed DepotInfo is relevant.
func finalDepotInfo(dir string) map[string]int {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	for _, name := range []string{"stderr.log", "stdout.log"} {
		f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil && info.Mode().IsRegular() {
			if depot := maa.ParseRecognition(f).Depot; depot != nil {
				return depot
			}
		}
	}
	return nil
}

// filterHUD drops inconsistent readings and reports whether all three remain.
func filterHUD(counts, depot map[string]int) bool {
	complete := true
	for _, id := range []string{"4001", "4002", "4003"} {
		if value, ok := counts[id]; !ok || !maa.HUDConsistent(depot, id, value) {
			delete(counts, id)
			complete = false
		}
	}
	return complete
}

func recoverDepotHUD(ctx context.Context, dev domain.DeviceAdapter, dir string, width int, counts map[string]int) {
	if ctx.Err() != nil {
		return
	}
	depot := finalDepotInfo(dir)
	if filterHUD(counts, depot) || width == 0 || ctx.Err() != nil {
		return
	}
	// Only tap the in-game Back button on a verified Depot screen.
	// Android Back can instead open an exit dialog on Home.
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if dev.Tap(ctx, 95*width/1280, 42*width/1280) != nil {
		return
	}
	var previous map[string]int
	for _, delay := range []time.Duration{800 * time.Millisecond, 250 * time.Millisecond, 250 * time.Millisecond} {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		frame := captureDepotHUD(ctx, dev, dir)
		if !filterHUD(frame, depot) {
			continue
		}
		if maps.Equal(frame, previous) {
			maps.Copy(counts, frame)
			return
		}
		previous = frame
	}
}
