package device

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestRedroidColdBootAndNativeRecovery(test *testing.T) {
	dir := test.TempDir()
	test.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	test.Setenv("TRACE", filepath.Join(dir, "trace"))
	for name, script := range map[string]string{
		"docker": `#!/bin/sh
echo "docker $*" >> "$TRACE"
case "$*" in
 'compose up -d redroid') touch "$TRACE.up";;
 'compose --profile web ps --services --status running') if [ -f "$TRACE.up" ]; then echo redroid; fi;;
 'exec ws-scrcpy adb connect redroid:5555') echo 'connected to redroid:5555';;
esac
`,
		"adb": `#!/bin/sh
echo "adb $*" >> "$TRACE"
if [ "$1" = -s ]; then shift 2; fi
case "$*" in
 'shell getprop sys.boot_completed') echo 1;;
 'shell pm path android') echo package:/system/framework/framework-res.apk;;
 'shell ping '*) echo 'PING ak-conf.hypergryph.com (127.0.0.1)'; exit 1;;
 'shell ps -A -o PID,NAME') printf '321 com.hypergryph.arknights.bilibili:remote\n322 com.other.app\n';;
 'logcat -d -v brief')
   if [ -f "$TRACE.crashed" ]; then echo 'I/Unity: ICommonExtension';
   else touch "$TRACE.crashed"; echo 'Fatal signal 11 (SIGSEGV)'; fi;;
 'exec-out screencap -p') printf 'image';;
 'logcat -d -t 100') echo 'logcat';;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0700); err != nil {
			test.Fatal(err)
		}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			conn := upgradeStream(test, w, r)
			if conn != nil {
				defer conn.Close()
				_ = conn.WriteMessage(websocket.BinaryMessage, scrcpyInitial())
			}
		}
	}))
	defer upstream.Close()
	dev := NewRedroidAdapter(RedroidConfig{ComposeDir: dir, ScreenUpstream: upstream.URL, ColdBootSettle: time.Millisecond})
	ctx, cancel := context.WithTimeout(test.Context(), 12*time.Second)
	defer cancel()
	if err := dev.BootAndWait(ctx); err != nil {
		test.Fatal(err)
	}
	result, err := dev.PrelaunchGame(ctx, "", "", 3)
	if err != nil || result.Tries != 2 || result.Crashes != 1 || !result.ConfirmedOK {
		test.Fatal(result, err)
	}
	if err := dev.CaptureLogcat(ctx, filepath.Join(dir, "logcat"), 100); err != nil {
		test.Fatal(err)
	}
	if err := dev.Tap(ctx, 95, 42); err != nil {
		test.Fatal(err)
	}
	if err := dev.Swipe(ctx, 1100, 340, 220, 340, 230); err != nil {
		test.Fatal(err)
	}
	if err := dev.CaptureScreenshot(ctx, filepath.Join(dir, "image")); err != nil {
		test.Fatal(err)
	}
	for _, action := range []func(context.Context) error{dev.StartScreenServer, dev.StopScreenServer, dev.Shutdown} {
		if err := action(ctx); err != nil {
			test.Fatal(err)
		}
	}
	data, err := os.ReadFile(os.Getenv("TRACE"))
	if err != nil {
		test.Fatal(err)
	}
	trace := string(data)
	for _, expected := range []string{"adb -s 127.0.0.1:5555 shell input tap 95 42", "adb -s 127.0.0.1:5555 shell input swipe 1100 340 220 340 230", "docker compose up -d redroid", "adb connect 127.0.0.1:5555", "shell kill -9 321", "shell am start -n com.hypergryph.arknights.bilibili/com.u8.sdk.U8UnityContext", "docker compose --profile web up -d ws-scrcpy", "docker exec ws-scrcpy adb connect redroid:5555", "shell sync", "adb disconnect 127.0.0.1:5555", "docker compose --profile web down --remove-orphans"} {
		if !strings.Contains(trace, expected) {
			test.Errorf("missing %q: %s", expected, trace)
		}
	}
	if strings.Contains(trace, "kill -9 322") || strings.Count(trace, "logcat -c") != 2 {
		test.Fatal(trace)
	}
}

func TestSimConcurrentUseAndCancellation(test *testing.T) {
	dev := NewSimAdapter(SimConfig{})
	ctx := test.Context()
	var callers sync.WaitGroup
	for range 20 {
		callers.Go(func() {
			_ = dev.BootAndWait(ctx)
			_ = dev.StartScreenServer(ctx)
			_ = dev.LaunchGame(ctx, "", "")
			probe, err := dev.Probe(ctx)
			if err != nil || probe.ScreenRunning && !probe.ContainerRunning {
				test.Error(probe, err)
			}
			_ = dev.Shutdown(ctx)
		})
	}
	callers.Wait()
	blocked := NewSimAdapter(SimConfig{BootDelay: time.Hour})
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := blocked.BootAndWait(cancelled); !errors.Is(err, context.Canceled) {
		test.Fatal(err)
	}
}

func TestSanitizeAndroidPathAndSimVolumeFiles(t *testing.T) {
	for _, bad := range []string{"/etc/passwd", "/sdcard/../data", "/sdcard/foo;rm -rf /", "/sdcard/a'b"} {
		if _, err := SanitizeAndroidPath(bad); err == nil {
			t.Fatalf("expected error for unsafe path %q", bad)
		}
	}
	if p, err := SanitizeAndroidPath("/sdcard/Download/demo.txt"); err != nil || p != "/sdcard/Download/demo.txt" {
		t.Fatalf("unexpected clean path %q %v", p, err)
	}

	sim := NewSimAdapter(SimConfig{})
	ctx := t.Context()
	if err := sim.BootAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	v, err := sim.AdjustVolume(ctx, "up", nil)
	if err != nil || v.Level != 9 {
		t.Fatalf("expected volume 9, got %+v %v", v, err)
	}
	v, err = sim.AdjustVolume(ctx, "mute", nil)
	if err != nil || !v.Muted || v.Level != 0 {
		t.Fatalf("expected muted volume, got %+v %v", v, err)
	}

	tmpDir := t.TempDir()
	src := tmpDir + "/up.txt"
	dst := tmpDir + "/down.txt"
	if err := os.WriteFile(src, []byte("hello-redroid"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := sim.PushFile(ctx, src, "/sdcard/Download/up.txt"); err != nil {
		t.Fatal(err)
	}
	if err := sim.PullFile(ctx, "/sdcard/Download/up.txt", dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "hello-redroid" {
		t.Fatalf("roundtrip mismatch: %q %v", string(got), err)
	}
}

func upgradeStream(t *testing.T, w http.ResponseWriter, r *http.Request) *websocket.Conn {
	t.Helper()
	conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		t.Error(err)
	}
	return conn
}

func scrcpyInitial() []byte {
	return []byte("scrcpy_initial" + strings.Repeat("\x00", 100))
}

func TestWaitStreamReadyStopsOnSilentSocket(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
		want    error
	}{
		{"deadline", 300 * time.Millisecond, context.DeadlineExceeded},
		{"cancel", 5 * time.Second, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), tc.timeout)
			defer cancel()
			closed := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn := upgradeStream(t, w, r)
				if conn == nil {
					return
				}
				defer conn.Close()
				if tc.want == context.Canceled {
					cancel()
				}
				_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
				_, _, err := conn.ReadMessage()
				if errors.Is(err, os.ErrDeadlineExceeded) {
					t.Error("probe still open after cancellation")
				}
				close(closed)
			}))
			defer upstream.Close()
			if err := waitStreamReady(ctx, upstream.URL); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("probe did not close")
			}
		})
	}
}

func TestPingDNSReadyAndScreenConnectRetry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		output string
		err    error
		want   bool
	}{
		{
			name:   "cname resolved and ping succeeded",
			output: "PING 963zit0ajv1tq7ff.aliyunddos1005.com (110.75.170.197) 56(84) bytes of data.\n64 bytes from 110.75.170.197: icmp_seq=1 ttl=49 time=24.9 ms",
			err:    nil,
			want:   true,
		},
		{
			name:   "cname resolved but icmp blocked",
			output: "PING 963zit0ajv1tq7ff.aliyunddos1005.com (110.75.170.197) 56(84) bytes of data.\n1 packets transmitted, 0 received, 100% packet loss",
			err:    errors.New("exit status 1"),
			want:   true,
		},
		{
			name:   "dns failure rejected",
			output: "ping: unknown host ak-conf.hypergryph.com",
			err:    errors.New("exit status 2"),
			want:   false,
		},
		{
			name:   "empty output error rejected",
			output: "",
			err:    errors.New("adb offline"),
			want:   false,
		},
	} {
		if got := pingDNSReady(tc.output, tc.err); got != tc.want {
			t.Errorf("%s: pingDNSReady(%q, %v) = %v, want %v", tc.name, tc.output, tc.err, got, tc.want)
		}
	}

	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("COUNT_FILE", filepath.Join(dir, "count"))
	dockerStub := `#!/bin/sh
case "$*" in
  'exec ws-scrcpy adb connect redroid:5555')
    if [ -f "$COUNT_FILE" ]; then
      echo 'already connected to redroid:5555'
      exit 0
    fi
    touch "$COUNT_FILE"
    echo 'failed to connect to redroid:5555'
    exit 1
    ;;
esac
exit 0
`
	if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(dockerStub), 0700); err != nil {
		t.Fatal(err)
	}
	var httpTries, streamTries atomic.Int32
	closed := make(chan error, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if websocket.IsWebSocketUpgrade(r) {
			q := r.URL.Query()
			if httpTries.Load() < 2 || r.URL.Path != "/" || q.Get("action") != "proxy-adb" || q.Get("remote") != "tcp:8886" || q.Get("udid") != "redroid:5555" {
				t.Errorf("unexpected stream probe %s after %d HTTP requests", r.URL, httpTries.Load())
			}
			conn := upgradeStream(t, w, r)
			if conn == nil {
				return
			}
			defer conn.Close()
			switch streamTries.Add(1) {
			case 1:
				// ws-scrcpy can upgrade before the ADB forward reaches the device.
				_ = conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(4011, "not ready"))
				return
			case 2:
				_ = conn.WriteMessage(websocket.BinaryMessage, []byte("unexpected"))
				return
			}
			_ = conn.WriteMessage(websocket.BinaryMessage, scrcpyInitial())
			_ = conn.SetReadDeadline(time.Now().Add(time.Second))
			_, _, err := conn.ReadMessage()
			closed <- err
			return
		}
		if httpTries.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()
	dev := NewRedroidAdapter(RedroidConfig{ComposeDir: dir, ScreenUpstream: upstream.URL})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The retries take at least 1s + 250ms + 500ms. Neither the initial
	// connect budget nor the HTTP budget can cover the remaining phases.
	if err := dev.startScreenServer(ctx, 1600*time.Millisecond, 600*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("expected StartScreenServer retry to succeed: %v", err)
	}
	if streamTries.Load() != 3 {
		t.Fatalf("released screen before scrcpy initialization, got %d stream probes", streamTries.Load())
	}
	select {
	case err := <-closed:
		if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
			t.Fatalf("probe did not close normally: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("probe left WebSocket open")
	}
	if httpTries.Load() < 2 {
		t.Fatalf("expected StartScreenServer to wait for HTTP readiness, got %d tries", httpTries.Load())
	}
}

func TestGameLaunchPreservesForegroundAndResumesBackground(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	trace := filepath.Join(dir, "trace")
	t.Setenv("TRACE", trace)
	const adb = `#!/bin/sh
shift 2
echo "$*" >> "$TRACE"
case "$*" in
  'shell dumpsys activity activities') echo "  $FOCUS";;
  'shell pidof '*) echo 321;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(adb), 0700); err != nil {
		t.Fatal(err)
	}
	dev := NewRedroidAdapter(RedroidConfig{})
	ctx := t.Context()
	t.Setenv("FOCUS", "mResumedActivity: ActivityRecord{abc u0 com.hypergryph.arknights.bilibili/.Main t5}")
	if err := dev.LaunchGame(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	result, err := dev.PrelaunchGame(ctx, "", "", 5)
	if err != nil || !result.ConfirmedOK || result.Tries != 0 {
		t.Fatal(result, err)
	}
	// The official package is a prefix of the Bilibili package, but is not focused.
	if err := dev.LaunchGame(ctx, "com.hypergryph.arknights", ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOCUS", "topResumedActivity=ActivityRecord{abc u0 com.hypergryph.arknights/.Main t6}")
	if _, err := dev.PrelaunchGame(ctx, "", "", 5); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	if strings.Count(log, "shell am start ") != 2 || !strings.Contains(log, "-p com.hypergryph.arknights\n") ||
		!strings.Contains(log, "-n "+dev.cfg.BiliAct) || strings.Contains(log, "force-stop") || strings.Contains(log, "logcat") {
		t.Fatal(log)
	}
}

func TestSimPrelaunchReusesRunningGame(t *testing.T) {
	dev := NewSimAdapter(SimConfig{PrelaunchError: errors.New("unexpected cold launch")})
	ctx := t.Context()
	if err := dev.BootAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := dev.LaunchGame(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	if result, err := dev.PrelaunchGame(ctx, "", "", 5); err != nil || result.Tries != 0 || !result.ConfirmedOK {
		t.Fatal(result, err)
	}
}

func TestBootStopsWhenRedroidLeavesRunningServices(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("POLLED", filepath.Join(dir, "polled"))
	for name, body := range map[string]string{
		"docker": `case "$*" in
'compose --profile web ps --services --status running')
  echo ws-scrcpy
  if [ "$EXIT_DURING_POLL" = yes ] && [ ! -f "$POLLED" ]; then echo redroid; fi;;
'compose up -d redroid') exit 0;;
*) exit 64;;
esac`,
		"adb": `: > "$POLLED"; exit 1`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dev := NewRedroidAdapter(RedroidConfig{ComposeDir: dir, BootTimeout: 2 * time.Second})
	for _, duringPoll := range []string{"no", "yes"} {
		t.Setenv("EXIT_DURING_POLL", duringPoll)
		if err := dev.BootAndWait(t.Context()); err == nil || !strings.Contains(err.Error(), "提前退出") || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected early exit, got %v", err)
		}
		if _, err := os.Stat(os.Getenv("POLLED")); (err == nil) != (duringPoll == "yes") {
			t.Fatalf("unexpected ADB poll, exit during poll=%s: %v", duringPoll, err)
		}
	}
}

func TestBootExitCodeAndSlowADB(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("POLLS", filepath.Join(dir, "polls"))
	for name, script := range map[string]string{
		"docker": `case "$*" in
'compose up -d redroid') echo "redroid exited with code $EXIT_CODE" >&2; exit 1;;
'compose --profile web ps --services --status running') if [ -z "$EXIT_CODE" ]; then echo redroid; fi;;
*) exit 64;;
esac`,
		"adb": `case "$*" in
*'shell getprop sys.boot_completed')
  echo x >> "$POLLS"
  if [ "$(wc -l < "$POLLS")" -ge 3 ]; then echo 1; fi;;
*'shell pm path android') echo package:/system/framework/framework-res.apk;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dev := NewRedroidAdapter(RedroidConfig{ComposeDir: dir, BootTimeout: 5 * time.Second})
	for _, code := range []string{"0", "129"} {
		t.Setenv("EXIT_CODE", code)
		if err := dev.BootAndWait(t.Context()); err == nil || !strings.Contains(err.Error(), "退出码 "+code) {
			t.Fatalf("expected code %s, got %v", code, err)
		}
	}
	t.Setenv("EXIT_CODE", "")
	if err := dev.BootAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if polls, err := os.ReadFile(os.Getenv("POLLS")); err != nil || string(polls) != "x\nx\nx\n" {
		t.Fatalf("slow ADB polls %q: %v", polls, err)
	}
}
