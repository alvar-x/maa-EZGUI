package device

import (
	"cmp"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

type SimConfig struct {
	BootDelay, LaunchDelay, ScreenDelay, ShutdownDelay                 time.Duration
	BootError, LaunchError, PrelaunchError, ScreenError, ShutdownError error
	InitialProbe                                                       domain.DeviceProbe
	BootExitCode                                                       *int
}

type SimAdapter struct {
	cfg      SimConfig
	mu       sync.Mutex
	probe    domain.DeviceProbe
	game     string
	volLevel int
	volMax   int
	volMuted bool
	simFiles map[string][]byte
	simDirs  map[string]bool
}

var _ domain.DeviceAdapter = (*SimAdapter)(nil)

func NewSimAdapter(cfg SimConfig) *SimAdapter {
	return &SimAdapter{cfg: cfg, probe: cfg.InitialProbe}
}

func (dev *SimAdapter) Capabilities(context.Context) domain.Capabilities {
	return capabilities("sim", os.TempDir())
}

func (dev *SimAdapter) Probe(ctx context.Context) (domain.DeviceProbe, error) {
	dev.mu.Lock()
	defer dev.mu.Unlock()
	return dev.probe, ctx.Err()
}

func (dev *SimAdapter) change(ctx context.Context, delay time.Duration, fault error, needsBoot bool, apply func()) error {
	if err := wait(ctx, delay); err != nil {
		return err
	}
	dev.mu.Lock()
	defer dev.mu.Unlock()
	if fault != nil {
		return fault
	}
	if needsBoot && !dev.probe.BootCompleted {
		return errors.New("simulated device not ready")
	}
	apply()
	return nil
}

func (dev *SimAdapter) BootAndWait(ctx context.Context) error {
	if code := dev.cfg.BootExitCode; code != nil {
		if err := dev.change(ctx, 0, nil, false, func() { dev.probe = domain.DeviceProbe{}; dev.game = "" }); err != nil {
			return err
		}
		return bootExited(strconv.Itoa(*code))
	}
	return dev.change(ctx, dev.cfg.BootDelay, dev.cfg.BootError, false, func() {
		dev.probe.ContainerRunning, dev.probe.ADBConnected, dev.probe.BootCompleted = true, true, true
	})
}

func (dev *SimAdapter) launch(ctx context.Context, pkg string, fault error) (domain.PrelaunchResult, error) {
	pkg = cmp.Or(pkg, defaultBiliPkg)
	dev.mu.Lock()
	running := dev.game == pkg
	dev.mu.Unlock()
	if running {
		return domain.PrelaunchResult{ConfirmedOK: true, Detail: "already running"}, ctx.Err()
	}
	err := dev.change(ctx, dev.cfg.LaunchDelay, fault, true, func() { dev.game = pkg })
	return domain.PrelaunchResult{Tries: 1, ConfirmedOK: err == nil}, err
}

func (dev *SimAdapter) LaunchGame(ctx context.Context, pkg, activity string) error {
	_, err := dev.launch(ctx, pkg, dev.cfg.LaunchError)
	return err
}

func (dev *SimAdapter) PrelaunchGame(ctx context.Context, pkg, activity string, maxTries int) (domain.PrelaunchResult, error) {
	if maxTries <= 0 {
		return domain.PrelaunchResult{}, errors.New("invalid launch limit")
	}
	return dev.launch(ctx, pkg, dev.cfg.PrelaunchError)
}

func (dev *SimAdapter) ForceStopGame(ctx context.Context, pkg string) error {
	return dev.change(ctx, 0, nil, true, func() {
		if dev.game == cmp.Or(pkg, defaultBiliPkg) {
			dev.game = ""
		}
	})
}

func (dev *SimAdapter) StartScreenServer(ctx context.Context) error {
	return dev.change(ctx, dev.cfg.ScreenDelay, dev.cfg.ScreenError, true, func() { dev.probe.ScreenRunning = true })
}

func (dev *SimAdapter) StopScreenServer(ctx context.Context) error {
	return dev.change(ctx, dev.cfg.ScreenDelay, nil, false, func() { dev.probe.ScreenRunning = false })
}

func (dev *SimAdapter) Shutdown(ctx context.Context) error {
	return dev.change(ctx, dev.cfg.ShutdownDelay, dev.cfg.ShutdownError, false, func() { dev.probe = domain.DeviceProbe{}; dev.game = "" })
}

func (dev *SimAdapter) Tap(ctx context.Context, x, y int) error {
	return ctx.Err()
}

func (dev *SimAdapter) Swipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	return ctx.Err()
}

func (dev *SimAdapter) CaptureScreenshot(ctx context.Context, path string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	return errors.Join(png.Encode(file, image.NewGray(image.Rect(0, 0, 128, 72))), file.Close())
}

func (dev *SimAdapter) CaptureLogcat(ctx context.Context, path string, lines int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.WriteFile(path, []byte("simulated logcat\n"), 0600)
}
