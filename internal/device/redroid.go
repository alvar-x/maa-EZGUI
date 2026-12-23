package device

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

const defaultBiliPkg = "com.hypergryph.arknights.bilibili"

type RedroidConfig struct {
	ComposeDir, ADBAddr, ScreenUpstream, BiliPkg, BiliAct string
	BootTimeout, NetTimeout, ColdBootSettle               time.Duration
}

type RedroidAdapter struct{ cfg RedroidConfig }

var _ domain.DeviceAdapter = (*RedroidAdapter)(nil)

func NewRedroidAdapter(cfg RedroidConfig) *RedroidAdapter {
	cfg.ComposeDir = cmp.Or(cfg.ComposeDir, "/srv/stacks/redroid")
	cfg.ADBAddr = cmp.Or(cfg.ADBAddr, "127.0.0.1:5555")
	cfg.ScreenUpstream = cmp.Or(cfg.ScreenUpstream, "http://127.0.0.1:8000")
	cfg.BiliPkg = cmp.Or(cfg.BiliPkg, defaultBiliPkg)
	cfg.BiliAct = cmp.Or(cfg.BiliAct, cfg.BiliPkg+"/com.u8.sdk.U8UnityContext")
	cfg.BootTimeout = cmp.Or(cfg.BootTimeout, 120*time.Second)
	cfg.NetTimeout = cmp.Or(cfg.NetTimeout, 45*time.Second)
	cfg.ColdBootSettle = cmp.Or(cfg.ColdBootSettle, 5*time.Second)
	return &RedroidAdapter{cfg}
}

func capabilities(kind, dir string) domain.Capabilities {
	host, _ := os.Hostname()
	caps := domain.Capabilities{NodeName: host, Arch: runtime.GOARCH, TargetKind: kind, CanPowerControl: true, CanStreamScreen: true, CanInstallAPK: true, CanRunMAA: true}
	var stat syscall.Statfs_t
	if syscall.Statfs(dir, &stat) == nil || syscall.Statfs("/", &stat) == nil {
		caps.DiskFreeBytes = stat.Bavail * uint64(stat.Bsize)
		caps.DiskTotalBytes = stat.Blocks * uint64(stat.Bsize)
	}
	return caps
}

func (dev *RedroidAdapter) Capabilities(context.Context) domain.Capabilities {
	return capabilities("redroid", dev.cfg.ComposeDir)
}

func command(ctx context.Context, timeout time.Duration, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if exit, ok := err.(*exec.ExitError); ok {
		err = fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
	}
	return strings.TrimSpace(string(output)), err
}

func commandCombined(ctx context.Context, timeout time.Duration, dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.WaitDelay = time.Second
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		err = fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), err
}

func (dev *RedroidAdapter) compose(ctx context.Context, args ...string) (string, error) {
	return command(ctx, 60*time.Second, dev.cfg.ComposeDir, "docker", append([]string{"compose"}, args...)...)
}

func (dev *RedroidAdapter) adb(ctx context.Context, args ...string) (string, error) {
	return command(ctx, 5*time.Second, "", "adb", append([]string{"-s", dev.cfg.ADBAddr}, args...)...)
}

func (dev *RedroidAdapter) services(ctx context.Context) (domain.DeviceProbe, error) {
	var probe domain.DeviceProbe
	services, err := dev.compose(ctx, "--profile", "web", "ps", "--services", "--status", "running")
	if err != nil {
		return probe, err
	}
	probe.ContainerRunning = slices.Contains(strings.Fields(services), "redroid")
	probe.ScreenRunning = slices.Contains(strings.Fields(services), "ws-scrcpy")
	return probe, nil
}

func (dev *RedroidAdapter) Probe(ctx context.Context) (domain.DeviceProbe, error) {
	probe, err := dev.services(ctx)
	if err != nil {
		return probe, err
	}
	if probe.ContainerRunning {
		state, err := dev.adb(ctx, "get-state")
		probe.ADBConnected = err == nil && state == "device"
		boot, err := dev.adb(ctx, "shell", "getprop", "sys.boot_completed")
		probe.BootCompleted = err == nil && boot == "1"
	}
	return probe, ctx.Err()
}

func wait(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return ctx.Err()
	}
}

// The privileged helper only lists running services. Never confuse the
// compose process status with the container's exit code.
var composeExit = regexp.MustCompile(`(?i)\bredroid\s+exited (?:with code |\()([0-9]+)\b`)

func bootExited(code string) error {
	detail := "当前服务列表不提供退出码"
	if code != "" {
		detail = "退出码 " + code
	}
	return fmt.Errorf("%w（%s），请查看排障手册与兼容性记录", domain.ErrBootExited, detail)
}

func (dev *RedroidAdapter) redroidExitCode(ctx context.Context) string {
	out, err := dev.compose(ctx, "ps", "-a", "--format", "{{.State}}:{{.ExitCode}}", "redroid")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(out) {
		state, code, ok := strings.Cut(strings.TrimSpace(line), ":")
		if ok && (strings.EqualFold(state, "exited") || strings.EqualFold(state, "dead")) && code != "" {
			return code
		}
	}
	return ""
}

func (dev *RedroidAdapter) checkBootRunning(ctx context.Context) error {
	probe, err := dev.services(ctx)
	if err != nil {
		return err
	}
	if !probe.ContainerRunning {
		return bootExited(dev.redroidExitCode(ctx))
	}
	return nil
}

func (dev *RedroidAdapter) BootAndWait(ctx context.Context) error {
	boot, cancel := context.WithTimeout(ctx, dev.cfg.BootTimeout)
	defer cancel()
	probe, err := dev.services(boot)
	if err != nil {
		return err
	}
	if !probe.ContainerRunning {
		out, err := commandCombined(boot, 60*time.Second, dev.cfg.ComposeDir, "docker", "compose", "up", "-d", "redroid")
		if err != nil {
			out += "\n" + err.Error()
		}
		if match := composeExit.FindStringSubmatch(out); match != nil {
			return bootExited(match[1])
		}
		if err != nil {
			return err
		}
	}
	for {
		if err := dev.checkBootRunning(boot); err != nil {
			return err
		}
		_, _ = command(boot, 5*time.Second, "", "adb", "connect", dev.cfg.ADBAddr)
		completed, err := dev.adb(boot, "shell", "getprop", "sys.boot_completed")
		if err == nil && completed == "1" {
			if path, err := dev.adb(boot, "shell", "pm", "path", "android"); err == nil && strings.HasPrefix(path, "package:") {
				break
			}
		}
		if err := wait(boot, time.Second); err != nil {
			return fmt.Errorf("redroid boot: %w", err)
		}
	}
	network, stop := context.WithTimeout(ctx, dev.cfg.NetTimeout)
	defer stop()
	var lastDNSOut string
	for {
		output, pingErr := dev.adb(network, "shell", "ping", "-c", "1", "-W", "2", "ak-conf.hypergryph.com")
		if pingDNSReady(output, pingErr) {
			break
		}
		if err := dev.checkBootRunning(network); err != nil {
			return err
		}
		if output != "" {
			lastDNSOut = output
		} else if pingErr != nil {
			lastDNSOut = pingErr.Error()
		}
		if err := wait(network, time.Second); err != nil {
			if lastDNSOut != "" {
				return fmt.Errorf("redroid DNS: %w (last probe: %s)", err, lastDNSOut)
			}
			return fmt.Errorf("redroid DNS: %w", err)
		}
	}
	if !probe.ContainerRunning {
		if err := wait(ctx, dev.cfg.ColdBootSettle); err != nil {
			return err
		}
		return dev.checkBootRunning(ctx)
	}
	return ctx.Err()
}

// pingDNSReady returns true when ping succeeded or resolved the target to an IP address
// (including across CDN/DDoS CNAMEs where Android iputils prints the canonical name rather
// than the queried hostname, and networks that drop ICMP echo replies after DNS resolves).
func pingDNSReady(output string, err error) bool {
	if err == nil {
		return true
	}
	firstLine, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	if !strings.HasPrefix(firstLine, "PING ") {
		return false
	}
	openIdx := strings.IndexByte(firstLine, '(')
	closeIdx := strings.IndexByte(firstLine, ')')
	return openIdx > len("PING ") && closeIdx > openIdx+1
}

var pkgName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.]*$`)
var component = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.]*/[a-zA-Z0-9_.]+$`)
var crash = regexp.MustCompile(`CrashSightReport-Native|Fatal signal (11|4)\b|SIGSEGV`)
var resumedActivity = regexp.MustCompile(`(?m)^\s*(?:mResumedActivity|topResumedActivity|ResumedActivity)[:=]\s*ActivityRecord\{[^}\n]*?\s([a-zA-Z0-9_.]+)/`)

func (dev *RedroidAdapter) alive(ctx context.Context, pkg string) bool {
	output, err := dev.adb(ctx, "shell", "pidof", pkg)
	return err == nil && output != ""
}

func (dev *RedroidAdapter) foreground(ctx context.Context, pkg string) bool {
	output, err := dev.adb(ctx, "shell", "dumpsys", "activity", "activities")
	if err == nil {
		if match := resumedActivity.FindStringSubmatch(output); match != nil {
			return match[1] == pkg
		}
	}
	// If Android cannot report focus, avoid interrupting an existing session.
	return dev.alive(ctx, pkg)
}

func (dev *RedroidAdapter) gameTarget(pkg, activity string) (string, string, error) {
	pkg = cmp.Or(pkg, dev.cfg.BiliPkg)
	if pkg == dev.cfg.BiliPkg {
		activity = cmp.Or(activity, dev.cfg.BiliAct)
	}
	if !pkgName.MatchString(pkg) || (activity != "" && (!component.MatchString(activity) || !strings.HasPrefix(activity, pkg+"/"))) {
		return "", "", errors.New("invalid Android package or component")
	}
	return pkg, activity, nil
}

func (dev *RedroidAdapter) LaunchGame(ctx context.Context, pkg, activity string) error {
	pkg, activity, err := dev.gameTarget(pkg, activity)
	if err != nil {
		return err
	}
	if dev.foreground(ctx, pkg) {
		return nil
	}
	return dev.start(ctx, pkg, activity)
}

func (dev *RedroidAdapter) start(ctx context.Context, pkg, activity string) error {
	args := []string{"shell", "am", "start", "-n", activity}
	if activity == "" {
		// Other distributions use their own launcher activity.
		args = []string{"shell", "am", "start", "-a", "android.intent.action.MAIN", "-c", "android.intent.category.LAUNCHER", "-p", pkg}
	}
	output, err := dev.adb(ctx, args...)
	if err == nil && strings.Contains(output, "Error") {
		return errors.New(output)
	}
	return err
}

func (dev *RedroidAdapter) ForceStopGame(ctx context.Context, pkg string) error {
	pkg = cmp.Or(pkg, dev.cfg.BiliPkg)
	if !pkgName.MatchString(pkg) {
		return errors.New("invalid Android package")
	}
	if _, err := dev.adb(ctx, "shell", "am", "force-stop", pkg); err != nil {
		return err
	}
	output, err := dev.adb(ctx, "shell", "ps", "-A", "-o", "PID,NAME")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(output, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || (fields[1] != pkg && !strings.HasPrefix(fields[1], pkg+":")) {
			continue
		}
		if pid, err := strconv.Atoi(fields[0]); err == nil && pid > 1 {
			_, _ = dev.adb(ctx, "shell", "kill", "-9", strconv.Itoa(pid))
		}
	}
	return ctx.Err()
}

func (dev *RedroidAdapter) PrelaunchGame(ctx context.Context, pkg, activity string, maxTries int) (domain.PrelaunchResult, error) {
	var result domain.PrelaunchResult
	pkg, activity, err := dev.gameTarget(pkg, activity)
	if err != nil {
		return result, err
	}
	if maxTries <= 0 {
		return result, errors.New("invalid launch limit")
	}
	if dev.foreground(ctx, pkg) {
		return domain.PrelaunchResult{ConfirmedOK: true, Detail: "already running"}, nil
	}
	if dev.alive(ctx, pkg) {
		return domain.PrelaunchResult{Tries: 1, Detail: "resume background game"}, dev.start(ctx, pkg, activity)
	}
	for result.Tries < maxTries {
		result.Tries++
		if err := dev.ForceStopGame(ctx, pkg); err != nil {
			return result, err
		}
		if _, err := dev.adb(ctx, "logcat", "-c"); err != nil {
			return result, err
		}
		if err := dev.start(ctx, pkg, activity); err != nil {
			return result, err
		}
		deadline := time.Now().Add(24 * time.Second)
		for {
			if err := wait(ctx, min(time.Until(deadline), 2*time.Second)); err != nil {
				return result, err
			}
			logs, err := dev.adb(ctx, "logcat", "-d", "-v", "brief")
			if err != nil {
				return result, err
			}
			if crash.MatchString(logs) {
				result.Crashes++
				break
			}
			for line := range strings.SplitSeq(logs, "\n") {
				if strings.Contains(line, "Unity") && strings.Contains(line, "ICommonExtension") {
					result.ConfirmedOK = true
					result.Detail = "Unity ICommonExtension"
					return result, nil
				}
			}
			if !time.Now().Before(deadline) {
				if dev.alive(ctx, pkg) {
					result.Detail = "alive after 24s"
					return result, nil
				}
				break
			}
		}
	}
	return result, fmt.Errorf("game failed to launch after %d tries", result.Tries)
}

func (dev *RedroidAdapter) StartScreenServer(ctx context.Context) error {
	return dev.startScreenServer(ctx, 15*time.Second, 15*time.Second, 20*time.Second)
}

func (dev *RedroidAdapter) startScreenServer(ctx context.Context, connectTimeout, httpTimeout, streamTimeout time.Duration) error {
	if _, err := dev.compose(ctx, "--profile", "web", "up", "-d", "ws-scrcpy"); err != nil {
		return err
	}
	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	var lastOut string
	var lastErr error
	for {
		output, err := command(connectCtx, 5*time.Second, "", "docker", "exec", "ws-scrcpy", "adb", "connect", "redroid:5555")
		if err == nil && strings.Contains(output, "connected to redroid:5555") {
			break
		}
		lastOut, lastErr = output, err
		if wErr := wait(connectCtx, time.Second); wErr != nil {
			if lastErr != nil {
				return fmt.Errorf("ws-scrcpy adb connect: %w", lastErr)
			}
			return fmt.Errorf("ws-scrcpy adb connect: %s", lastOut)
		}
	}
	httpCtx, cancelHTTP := context.WithTimeout(ctx, httpTimeout)
	defer cancelHTTP()
	if err := waitHTTPReady(httpCtx, dev.cfg.ScreenUpstream); err != nil {
		return err
	}
	streamCtx, cancelStream := context.WithTimeout(ctx, streamTimeout)
	defer cancelStream()
	return waitStreamReady(streamCtx, dev.cfg.ScreenUpstream)
}

// ws-scrcpy starts the device server asynchronously when its ADB tracker sees
// Redroid. The proxy upgrades even if its own connection to port 8886 fails.
func waitStreamReady(ctx context.Context, upstream string) error {
	u, err := url.Parse(upstream)
	if err != nil {
		return err
	}
	u.Scheme = strings.Replace(u.Scheme, "http", "ws", 1)
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	u.RawQuery = "action=proxy-adb&remote=tcp%3A8886&udid=redroid%3A5555"
	for {
		if err := probeStream(ctx, u.String()); err == nil {
			return nil
		}
		if err := wait(ctx, 250*time.Millisecond); err != nil {
			return fmt.Errorf("ws-scrcpy stream not ready: %w", err)
		}
	}
}

func probeStream(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Interrupt both a pending HTTP upgrade and a silent upgraded socket.
	dialer := websocket.Dialer{NetDialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err == nil {
			context.AfterFunc(ctx, func() { _ = conn.Close() })
		}
		return conn, err
	}}
	conn, _, err := dialer.DialContext(ctx, endpoint, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetReadLimit(64 << 10)
	kind, data, err := conn.ReadMessage()
	if err != nil {
		return err
	}
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(250*time.Millisecond))
	if kind != websocket.BinaryMessage || !bytes.HasPrefix(data, []byte("scrcpy_initial")) {
		return errors.New("missing scrcpy initialization message")
	}
	return nil
}

func waitHTTPReady(ctx context.Context, upstream string) error {
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, upstream, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			lastErr = fmt.Errorf("http %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if wErr := wait(ctx, 250*time.Millisecond); wErr != nil {
			if lastErr != nil {
				return fmt.Errorf("ws-scrcpy http not ready: %w", lastErr)
			}
			return fmt.Errorf("ws-scrcpy http not ready: %w", wErr)
		}
	}
}

func (dev *RedroidAdapter) StopScreenServer(ctx context.Context) error {
	_, err := dev.compose(ctx, "--profile", "web", "rm", "--stop", "--force", "ws-scrcpy")
	return err
}

func (dev *RedroidAdapter) Shutdown(ctx context.Context) error {
	_, _ = dev.adb(ctx, "shell", "sync")
	_, _ = command(ctx, 5*time.Second, "", "adb", "disconnect", dev.cfg.ADBAddr)
	_, err := dev.compose(ctx, "--profile", "web", "down", "--remove-orphans")
	return err
}

func (dev *RedroidAdapter) capture(ctx context.Context, path string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "adb", append([]string{"-s", dev.cfg.ADBAddr}, args...)...)
	cmd.Stdout = file
	return errors.Join(cmd.Run(), file.Close(), ctx.Err())
}

func (dev *RedroidAdapter) Tap(ctx context.Context, x, y int) error {
	_, err := dev.adb(ctx, "shell", "input", "tap", strconv.Itoa(x), strconv.Itoa(y))
	return err
}

func (dev *RedroidAdapter) Swipe(ctx context.Context, x1, y1, x2, y2, durationMs int) error {
	_, err := dev.adb(ctx, "shell", "input", "swipe", strconv.Itoa(x1), strconv.Itoa(y1), strconv.Itoa(x2), strconv.Itoa(y2), strconv.Itoa(durationMs))
	return err
}

func (dev *RedroidAdapter) CaptureScreenshot(ctx context.Context, path string) error {
	return dev.capture(ctx, path, "exec-out", "screencap", "-p")
}

func (dev *RedroidAdapter) CaptureLogcat(ctx context.Context, path string, lines int) error {
	return dev.capture(ctx, path, "logcat", "-d", "-t", strconv.Itoa(max(1, lines)))
}
