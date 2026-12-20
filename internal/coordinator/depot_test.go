package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/png"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestDepotCaptureTrigger(t *testing.T) {
	steps := []domain.CompiledStep{{Ordinal: 1, MAAType: "Depot"}, {Ordinal: 2, MAAType: "StartUp"}, {Ordinal: 3, MAAType: "Depot"}}
	req := domain.ExecutionRequest{BundleID: "system", Compiled: domain.CompiledTask{Steps: steps}}
	trigger := depotCaptureTrigger(req)
	if trigger == nil || trigger(domain.StepEvent{Kind: domain.StepEventStart, TaskType: "Depot", Ordinal: 1}) ||
		trigger(domain.StepEvent{Kind: domain.StepEventStart, TaskType: "StartUp", Ordinal: 2}) ||
		!trigger(domain.StepEvent{Kind: domain.StepEventCompleted, TaskType: "StartUp", Ordinal: 2}) ||
		trigger(domain.StepEvent{Kind: domain.StepEventStart, TaskType: "Depot", Ordinal: 3}) {
		t.Fatal("expected only the StartUp preceding the last Depot")
	}
	req.Compiled.Steps = steps[:1]
	if !depotCaptureTrigger(req)(domain.StepEvent{Kind: domain.StepEventStart, TaskType: "Depot", Ordinal: 1}) {
		t.Fatal("missed standalone Depot")
	}
	req.BundleID = "sim"
	if depotCaptureTrigger(req) != nil {
		t.Fatal("simulated capture")
	}
	req.BundleID = "system"
	req.DryRunOnly = true
	if depotCaptureTrigger(req) != nil {
		t.Fatal("dry-run capture")
	}
	req.DryRunOnly = false
	req.Compiled.Steps = steps[1:2]
	if depotCaptureTrigger(req) != nil {
		t.Fatal("no Depot")
	}
}

type frameDevice struct {
	domain.DeviceAdapter
	fail bool
}

func (d frameDevice) CaptureScreenshot(ctx context.Context, path string) error {
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("missing timeout")
	}
	if d.fail {
		return errors.New("adb not ready")
	}
	frame, err := os.ReadFile("../maa/testdata/home_bar.png")
	if err != nil {
		return err
	}
	return os.WriteFile(path, frame, 0600)
}

func TestCaptureDepotHUD(t *testing.T) {
	dir := t.TempDir()
	for _, dev := range []domain.DeviceAdapter{frameDevice{fail: true}, device.NewSimAdapter(device.SimConfig{})} {
		saveDepotCounts(dir, captureDepotHUD(t.Context(), dev, dir))
		files, err := os.ReadDir(dir)
		must(t, err)
		if len(files) != 0 {
			t.Fatal(files)
		}
	}
	saveDepotCounts(dir, captureDepotHUD(t.Context(), frameDevice{}, dir))
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 1 || files[0].Name() != maa.HUDArtifact {
		t.Fatal(files)
	}
	info, err := files[0].Info()
	must(t, err)
	if info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	raw, err := os.ReadFile(filepath.Join(dir, maa.HUDArtifact))
	must(t, err)
	var got map[string]int
	must(t, json.Unmarshal(raw, &got))
	if !maps.Equal(got, map[string]int{"4001": 1237654, "4003": 93021, "4002": 78}) {
		t.Fatal(got)
	}
}

const permitDir = "../maa/testdata/permits"

type depotExecutor struct {
	*maa.SimExecutor
	log string
}

func (e depotExecutor) Run(ctx context.Context, req domain.ExecutionRequest, emit func(domain.StepEvent)) (domain.ExecutionOutcome, error) {
	out, err := e.SimExecutor.Run(ctx, req, emit)
	if err == nil && e.log != "" {
		err = os.WriteFile(filepath.Join(req.AttemptDir, "stderr.log"), []byte(e.log), 0600)
	}
	return out, err
}

func (depotExecutor) ActiveBundleID(context.Context) (string, error) { return "system", nil }
func (depotExecutor) ResourceDir(context.Context) (string, error)    { return permitDir, nil }

type depotDevice struct {
	*device.SimAdapter
	frames           []string
	captures, swipes int
	taps             []image.Point
	tapAfter         int
	swipeErr         error
}

func (d *depotDevice) CaptureScreenshot(ctx context.Context, path string) error {
	d.captures++
	if d.captures > len(d.frames) {
		return errors.New("unexpected capture")
	}
	if _, ok := ctx.Deadline(); !ok {
		return errors.New("missing timeout")
	}
	frame, err := os.ReadFile(d.frames[d.captures-1])
	if err != nil {
		return err
	}
	return os.WriteFile(path, frame, 0600)
}
func (d *depotDevice) Tap(ctx context.Context, x, y int) error {
	d.taps = append(d.taps, image.Pt(x, y))
	d.tapAfter = d.captures
	return ctx.Err()
}
func (d *depotDevice) Swipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	d.swipes++
	if x1 <= x2 || y1 != y2 || durationMs <= 0 {
		return errors.New("expected a left swipe")
	}
	return d.swipeErr
}

const depotLog = `Depot: {"what":"DepotInfo","details":{"done":true,"data":"{\"4001\":1237000}"}}
Depot: {
  "what":"DepotInfo",
  "details":{"done":true,"data":"{\"4001\":1152000,\"4003\":18000}"}
}
Depot: {"what":"DepotInfo","details":{"done":false,"data":"{\"4001\":1237000}"}}
`

func TestRecoverDepotHUD(t *testing.T) {
	const exact = "../maa/testdata/home_long.png"
	const wrong = "../maa/testdata/home_bar.png"
	for _, tc := range []struct {
		name   string
		early  map[string]int
		frames []string
	}{
		{"truncated LMD and missing Orundum", map[string]int{"4001": 11526, "4002": 37}, []string{wrong, exact, exact}},
		{"only LMD inconsistent", map[string]int{"4001": 11526, "4002": 37, "4003": 18960}, []string{exact, exact}},
		{"only Orundum missing", map[string]int{"4001": 1152619, "4002": 37}, []string{exact, exact}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				must(t, os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(depotLog), 0600))
				dev := &depotDevice{frames: tc.frames}
				counts := tc.early
				counts["7003"], counts["7004"] = 19, 1
				start := time.Now()
				recoverDepotHUD(t.Context(), dev, dir, 1920, counts)
				if len(dev.taps) != 1 || dev.taps[0] != image.Pt(142, 63) || dev.captures != len(tc.frames) {
					t.Fatalf("taps %v, captures %d", dev.taps, dev.captures)
				}
				if elapsed := time.Since(start); elapsed != 800*time.Millisecond+time.Duration(len(tc.frames)-1)*250*time.Millisecond {
					t.Errorf("capture timing %v", elapsed)
				}
				if !maps.Equal(counts, map[string]int{"4001": 1152619, "4002": 37, "4003": 18960, "7003": 19, "7004": 1}) {
					t.Fatal(counts)
				}
			})
		})
	}
}

func TestPostDepotCapture(t *testing.T) {
	const home = "../maa/testdata/home_bar.png"
	const exact = "../maa/testdata/home_long.png"
	const single = permitDir + "/7003.png"
	const ten = permitDir + "/7004.png"
	for _, tc := range []struct {
		name                string
		frames              []string
		swipeErr            error
		failOrdinal         int
		nextStep            bool
		captures, swipes    int
		wantSingle, wantTen bool
		log                 string
		backAfter           int
		wantExact           bool
	}{
		{name: "consistent skips back", log: depotLog, frames: []string{exact, ten, single}, captures: 3, swipes: 1, wantSingle: true, wantTen: true, wantExact: true},
		{name: "missing early HUD", log: depotLog, frames: []string{"", ten, single, exact, exact}, captures: 5, swipes: 1, backAfter: 3, wantSingle: true, wantTen: true, wantExact: true},
		{name: "both found", frames: []string{home, ten, single, ten}, captures: 3, swipes: 1, wantSingle: true, wantTen: true},
		{name: "no home frame", frames: []string{"", single, single}, captures: 6, swipes: 1, backAfter: 3, wantSingle: true},
		{name: "unchanged", frames: []string{home, ten, ten, single}, captures: 3, swipes: 1, wantTen: true},
		{name: "capture failure", frames: []string{home, ""}, captures: 2},
		{name: "swipe failure", frames: []string{home, single}, swipeErr: errors.New("adb error"), captures: 2, swipes: 1, wantSingle: true},
		{name: "not depot", frames: []string{home, home}, captures: 2},
		{name: "left depot before retry", frames: []string{"", single, home}, captures: 3, swipes: 1, wantSingle: true},
		{name: "failed depot", frames: []string{home, ten}, failOrdinal: 1, captures: 1},
		{name: "followed by another task", frames: []string{home, ten}, nextStep: true, captures: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := store.Open(":memory:")
			must(t, err)
			defer db.Close()
			dir := t.TempDir()
			dev := &depotDevice{SimAdapter: device.NewSimAdapter(device.SimConfig{}), frames: tc.frames, swipeErr: tc.swipeErr}
			exec := depotExecutor{SimExecutor: maa.NewSimExecutor(maa.SimConfig{FailOrdinal: tc.failOrdinal}), log: tc.log}
			clock := &testClock{now: time.Now()}
			coord := New(Config{Store: db, Device: dev, Executor: exec, Clock: clock, AttemptsDir: dir})
			must(t, coord.Start(t.Context()))
			defer coord.Stop(t.Context())
			fix := &fixture{Coordinator: coord, clock: clock, db: db}
			steps := []domain.CompiledStep{{Ordinal: 1, MAAType: "Depot"}}
			if tc.log != "" {
				steps = []domain.CompiledStep{{Ordinal: 1, MAAType: "StartUp"}, {Ordinal: 2, MAAType: "Depot"}}
			}
			if tc.nextStep {
				steps = append(steps, domain.CompiledStep{Ordinal: 2, MAAType: "Fight"})
			}
			snapshot, err := json.Marshal(domain.RunSnapshot{Compiled: &domain.CompiledTask{Steps: steps}})
			must(t, err)
			fix.queueSnapshot(t, "depot", "manual", nil, string(snapshot))
			want := domain.RunSucceeded
			if tc.failOrdinal > 0 {
				want = domain.RunFailed
			}
			run := fix.waitRun(t, "depot", want)
			if dev.captures != tc.captures || dev.swipes != tc.swipes {
				t.Errorf("captures %d, swipes %d", dev.captures, dev.swipes)
			}
			if dev.tapAfter != tc.backAfter || (tc.backAfter > 0 && (len(dev.taps) != 1 || dev.taps[0] != image.Pt(95, 42))) {
				t.Errorf("Back taps %v after capture %d, want after %d", dev.taps, dev.tapAfter, tc.backAfter)
			}
			attempt := filepath.Join(dir, run.LatestAttempt.ID)
			files, err := os.ReadDir(attempt)
			must(t, err)
			wantFiles := 1
			if tc.log != "" {
				wantFiles++
			}
			if len(files) != wantFiles || files[0].Name() != maa.HUDArtifact {
				t.Fatalf("artifacts %v", files)
			}
			raw, err := os.ReadFile(filepath.Join(attempt, maa.HUDArtifact))
			must(t, err)
			var got map[string]int
			must(t, json.Unmarshal(raw, &got))
			expected := map[string]int{}
			if tc.frames[0] == home {
				expected = map[string]int{"4001": 1237654, "4002": 78, "4003": 93021}
			}
			if tc.wantExact {
				expected = map[string]int{"4001": 1152619, "4002": 37, "4003": 18960}
			}
			if tc.wantSingle {
				expected["7003"] = 105
			}
			if tc.wantTen {
				expected["7004"] = 1
			}
			if !maps.Equal(got, expected) {
				t.Fatalf("got %v, want %v", got, expected)
			}
		})
	}
}

func TestPermitScanPageLimit(t *testing.T) {
	// Alternate two visually distinct empty grids. The fifth frame must
	// never be reached even when neither permit has been found.
	dir := t.TempDir()
	var frames []string
	for _, id := range []string{"7003", "7004"} {
		f, err := os.Open(filepath.Join(permitDir, id+".png"))
		must(t, err)
		src, err := png.Decode(f)
		f.Close()
		must(t, err)
		img := image.NewRGBA(src.Bounds())
		draw.Draw(img, img.Bounds(), image.NewUniform(src.At(20, 300)), image.Point{}, draw.Src)
		draw.Draw(img, image.Rect(0, 0, 1280, 90), src, image.Point{}, draw.Src)
		p := filepath.Join(t.TempDir(), id+".png")
		f, err = os.Create(p)
		must(t, err)
		must(t, png.Encode(f, img))
		must(t, f.Close())
		frames = append(frames, p)
	}
	dev := &depotDevice{frames: append(frames, frames...)}
	counts := map[string]int{}
	capturePermits(t.Context(), dev, depotExecutor{}, dir, counts)
	if dev.captures != 4 || dev.swipes != 3 || len(counts) != 0 {
		t.Fatalf("captures %d swipes %d counts %v", dev.captures, dev.swipes, counts)
	}
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 0 {
		t.Fatal(files)
	}
}
