// Package acceptance exercises the nine unattended-operation gates locally.
// Device, clock, release origin and Android toolchain are controlled fixtures.
package acceptance

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/coordinator"
	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/incident"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/sequence"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func write(t *testing.T, name, content string) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(name), 0700))
	must(t, os.WriteFile(name, []byte(content), 0700))
}
func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	must(t, err)
	return string(b)
}
func TestGate1FrozenOffline(t *testing.T) {
	dir := t.TempDir()
	release := filepath.Join(dir, "releases/v1")
	write(t, filepath.Join(release, "manifest.json"), `{"hot_update":{"resource/tasks.json":"tasks.json"}}`)
	write(t, filepath.Join(release, "tasks.json"), "pinned")
	must(t, os.Mkdir(filepath.Join(release, "data"), 0700))
	write(t, filepath.Join(release, "bin/maa"), `#!/bin/sh
set -eu
test -z "${HTTP_PROXY-}${HTTPS_PROXY-}"
test ! -e "$MAA_CACHE_DIR/etag"
cfg="$MAA_CONFIG_DIR/cli.toml"
grep -q 'auto_update = false' "$cfg"
url=$(sed -n 's/^api_url = "\(.*\)"$/\1/p' "$cfg")
case "$url" in http://127.0.0.1:*) ;; *) exit 44;; esac
test "$(curl --noproxy '*' -fsS "$url/resource/tasks.json")" = pinned
echo local > "$MAA_CACHE_DIR/etag"
if [ "$#" = 6 ]; then test "$6" = --dry-run; else echo 'Fight Start' >&2; echo 'Fight Completed' >&2; fi
`)
	must(t, os.Symlink("releases/v1", filepath.Join(dir, "current")))
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	cli := maa.NewCLIExecutor(maa.CLIConfig{BundleRoot: dir})
	_, err := cli.DryRun(t.Context(), "[[tasks]]")
	must(t, err)
	_, err = cli.Run(t.Context(), domain.ExecutionRequest{AttemptDir: t.TempDir(), Compiled: domain.CompiledTask{TOML: "[[tasks]]", Steps: []domain.CompiledStep{{Ordinal: 1, MAAType: "Fight"}}}}, nil)
	must(t, err)
	if read(t, filepath.Join(release, "tasks.json")) != "pinned" {
		t.Fatal("mutated bundle")
	}
	if _, err := os.Stat(filepath.Join(release, "cache")); !os.IsNotExist(err) {
		t.Fatal("wrote bundle cache")
	}
}

type timer struct {
	at   time.Time
	fire func()
}

func (*timer) Stop() bool { return false } // Deliberately deliver already-dispatched timers.
type clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*timer
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) AfterFunc(d time.Duration, fn func()) coordinator.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := &timer{c.now.Add(d), fn}
	c.timers = append(c.timers, v)
	return v
}
func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due []*timer
	c.timers = slices.DeleteFunc(c.timers, func(v *timer) bool {
		if v.at.After(c.now) {
			return false
		}
		due = append(due, v)
		return true
	})
	c.mu.Unlock()
	for _, v := range due {
		v.fire()
	}
}
func open(t *testing.T, path string) (*store.Store, *task.Service) {
	st, err := store.Open(path)
	must(t, err)
	t.Cleanup(func() { st.Close() })
	reg, err := task.LoadRegistry()
	must(t, err)
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	must(t, svc.SeedDefaults(t.Context()))
	return st, svc
}

type bench struct {
	*coordinator.Coordinator
	st    *store.Store
	clock *clock
}

func start(t *testing.T, dev device.SimConfig, executor domain.MAAExecutor) bench {
	st, _ := open(t, ":memory:")
	c := &clock{now: time.Now()}
	adapter := device.NewSimAdapter(dev)
	coord := coordinator.New(coordinator.Config{Store: st, Clock: c, Device: adapter, Executor: executor, Collector: incident.NewCollector(st, adapter, nil), AttemptsDir: t.TempDir()})
	must(t, coord.Start(t.Context()))
	t.Cleanup(func() { must(t, coord.Stop(context.Background())) })
	return bench{coord, st, c}
}
func (b bench) queue(t *testing.T) {
	snap, _ := json.Marshal(domain.RunSnapshot{TaskName: "gate", Compiled: &domain.CompiledTask{NeedsGameStart: true, Steps: []domain.CompiledStep{{Ordinal: 1, StepInstanceID: "a", MAAType: "Fight"}, {Ordinal: 2, StepInstanceID: "b", MAAType: "Fight"}}}})
	now := b.clock.Now()
	expires := now.Add(2 * time.Hour).UnixMilli()
	_, err := b.st.InsertRun(t.Context(), domain.Run{ID: "r", Status: domain.RunQueued, Origin: domain.OriginSchedule, AvailableAt: now.UnixMilli(), CreatedAt: now.UnixMilli(), ExpiresAt: &expires, SnapshotJSON: string(snap)})
	must(t, err)
	must(t, b.TriggerDrain(t.Context()))
}
func (b bench) await(t *testing.T, status domain.RunStatus, n int) domain.RunSummary {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		snap, err := b.Snapshot(t.Context())
		must(t, err)
		for _, r := range snap.RecentRuns {
			if r.Status == status && r.LatestAttempt != nil && r.LatestAttempt.AttemptNo == n {
				return r
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("run never reached %s attempt %d", status, n)
	return domain.RunSummary{}
}
func TestGate2DuplicateFight(t *testing.T) {
	b := start(t, device.SimConfig{}, maa.NewSimExecutor(maa.SimConfig{}))
	b.queue(t)
	r := b.await(t, domain.RunSucceeded, 1)
	if len(r.Steps) != 2 {
		t.Fatal(r)
	}
	for i, v := range r.Steps {
		if v.TaskType != "Fight" || v.Status != domain.StepSucceeded || v.StepInstanceID != []string{"a", "b"}[i] || v.Ordinal != i+1 {
			t.Fatal(v)
		}
	}
	if *r.Steps[1].StartedAt < *r.Steps[0].FinishedAt {
		t.Fatal("out of order")
	}
}
func TestGate3Reconnect299(t *testing.T) {
	b := start(t, device.SimConfig{}, maa.NewSimExecutor(maa.SimConfig{}))
	lease, err := b.OpenGame(t.Context(), "first")
	must(t, err)
	must(t, b.ReleaseLease(t.Context(), lease.LeaseID))
	before, err := b.Snapshot(t.Context())
	must(t, err)
	b.clock.advance(599 * time.Second)
	_, err = b.OpenScreen(t.Context(), "reconnect")
	must(t, err)
	b.clock.advance(time.Second)
	after, err := b.Snapshot(t.Context())
	must(t, err)
	if before.GraceRemainingSec != 600 || after.Device.StateVersion <= before.Device.StateVersion || after.Device.DeviceState != domain.DeviceReady || after.Device.GraceUntil != nil {
		t.Fatal(before, after)
	}
}
func TestGate4LeaseDeferral(t *testing.T) {
	b := start(t, device.SimConfig{}, maa.NewSimExecutor(maa.SimConfig{}))
	lease, err := b.OpenGame(t.Context(), "play")
	must(t, err)
	b.queue(t)
	count, err := b.st.CountAttemptsByRun(t.Context(), "r")
	must(t, err)
	if count != 0 {
		t.Fatal("interrupted manual play")
	}
	must(t, b.ReleaseLease(t.Context(), lease.LeaseID))
	b.await(t, domain.RunSucceeded, 1)
}
func TestGate5ConcurrentEnqueueRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "db")
	st, svc := open(t, path)
	e := sequence.NewEngine(st, svc, nil)
	now := time.Date(2026, 1, 1, 7, 0, 0, 0, time.UTC)
	_, err := e.Apply(t.Context(), domain.ActiveSequence{Timezone: "UTC", RepeatMode: "loop", Blocks: []domain.SequenceBlock{{ID: "one", Kind: "single", RefID: "task-bili-daily", LocalTime: "08:00"}}}, 1, now)
	must(t, err)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := e.ExpandActiveSequence(t.Context(), now.Add(2*time.Hour)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	must(t, st.Close())
	st, svc = open(t, path)
	_, err = sequence.NewEngine(st, svc, nil).ExpandActiveSequence(t.Context(), now.Add(2*time.Hour))
	must(t, err)
	n, err := st.CountQueuedRuns(t.Context())
	must(t, err)
	if n != 1 {
		t.Fatal(n)
	}
}

type crash struct{ *maa.SimExecutor }

func (crash) Run(ctx context.Context, req domain.ExecutionRequest, emit func(domain.StepEvent)) (domain.ExecutionOutcome, error) {
	for _, name := range []string{"stdout.log", "stderr.log", "input.toml"} {
		if err := os.WriteFile(filepath.Join(req.AttemptDir, name), []byte("evidence"), 0600); err != nil {
			return domain.ExecutionOutcome{}, err
		}
	}
	emit(domain.StepEvent{Kind: domain.StepEventStart, Ordinal: 1, TaskType: "Fight"})
	return domain.ExecutionOutcome{ExitCode: -1, FailureClass: "crash"}, errors.New("lost process")
}
func TestGate6CrashBoundaries(t *testing.T) {
	sim := maa.NewSimExecutor(maa.SimConfig{})
	pre := start(t, device.SimConfig{PrelaunchError: errors.New("boot crash")}, sim)
	pre.queue(t)
	for i, d := range []int{30, 120, 300} {
		pre.await(t, domain.RunQueued, i+1)
		pre.clock.advance(time.Duration(d) * time.Second)
	}
	pre.await(t, domain.RunFailed, 4)
	mid := start(t, device.SimConfig{}, crash{sim})
	mid.queue(t)
	r := mid.await(t, domain.RunFailed, 1)
	if r.LatestAttempt.Status != domain.AttemptInterrupted {
		t.Fatal(r)
	}
	for _, name := range []string{"logcat.txt", "failure.png", "meta.json", "../../stdout.log", "../../stderr.log", "../../input.toml"} {
		if read(t, filepath.Join(r.LatestAttempt.EvidencePath, name)) == "" {
			t.Fatal(name)
		}
	}
	mid.clock.advance(10 * time.Minute)
	must(t, mid.TriggerDrain(t.Context()))
	n, err := mid.st.CountAttemptsByRun(t.Context(), "r")
	must(t, err)
	if n != 1 {
		t.Fatal("replayed unsafe step")
	}
}

type slot struct{}

func (slot) AcquireUpdateSlot(context.Context, string) (func(), error) { return func() {}, nil }
func TestGate7ActivationRecoveryRollback(t *testing.T) {
	st, svc := open(t, ":memory:")
	dir := t.TempDir()
	now := time.Now()
	src := &update.SimUpdateSource{Version: "one"}
	cfg := update.Config{DataDir: dir, Store: st, Tasks: svc, Coordinator: slot{}, Source: src, Now: func() time.Time { return now }}
	ctx := t.Context()
	m := update.New(cfg)
	must(t, m.Reconcile(ctx))
	must(t, m.Apply(ctx, "maa", true))
	first, err := m.Status(ctx)
	must(t, err)
	src.Version = "two"
	now = now.Add(time.Minute)
	must(t, m.Check(ctx, "maa"))
	must(t, m.Apply(ctx, "maa", true))
	second, err := m.Status(ctx)
	must(t, err)
	link := filepath.Join(dir, "maa/current")
	c := *second.MAA.Candidate
	for _, after := range []bool{false, true} {
		c.Status = "activating"
		must(t, st.SaveUpdate(ctx, c))
		must(t, os.Remove(link))
		must(t, os.Symlink("releases/"+first.MAA.Candidate.ID, link))
		must(t, os.Symlink("releases/"+c.ID, link+".new"))
		if after {
			must(t, os.Rename(link+".new", link))
		}
		m = update.New(cfg)
		must(t, m.Reconcile(ctx))
		snap, err := m.Status(ctx)
		must(t, err)
		if after && snap.MAA.CurrentVersion != "two" || !after && snap.MAA.CurrentVersion != "one" {
			t.Fatal(snap)
		}
		if _, err := os.Stat(link + ".new"); !os.IsNotExist(err) {
			t.Fatal("stale intent")
		}
		if read(t, filepath.Join(link, "manifest.json")) == "" {
			t.Fatal("partial release")
		}
	}
	must(t, m.Rollback(ctx))
	now = now.Add(59 * time.Minute)
	m.Tick(ctx)
	snap, err := m.Status(ctx)
	must(t, err)
	if snap.MAA.CurrentVersion != "one" || !slices.Contains(snap.MAA.SkippedVersions, c.IdentityHash) {
		t.Fatal(snap)
	}
}

type apkSource struct {
	payload []byte
	short   bool
}

func (s apkSource) Discover(context.Context, string) (update.Manifest, error) {
	return update.Manifest{URL: "https://fixture.invalid/app.apk", Version: "next", VersionCode: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256(s.payload)), Size: int64(len(s.payload))}, nil
}
func (s apkSource) Open(context.Context, string, update.Manifest) (io.ReadCloser, error) {
	b := s.payload
	if s.short {
		b = b[:len(b)/2]
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

type installer struct {
	calls int
	code  int64
}

func (i *installer) Installed(context.Context) (int64, string, error) { return i.code, "old", nil }
func (i *installer) FreeBytes(context.Context) (int64, error)         { return 20 << 30, nil }
func (i *installer) Install(context.Context, string) error            { i.calls++; return nil }
func TestGate8APKRejections(t *testing.T) {
	for _, bad := range []string{"package", "signature", "abi", "truncated", "downgrade"} {
		t.Run(bad, func(t *testing.T) {
			st, svc := open(t, ":memory:")
			dir := t.TempDir()
			var b bytes.Buffer
			zipw := zip.NewWriter(&b)
			names := []string{"AndroidManifest.xml"}
			if bad != "abi" {
				names = append(names, "lib/arm64-v8a/libgame.so")
			}
			for _, name := range names {
				f, err := zipw.Create(name)
				must(t, err)
				_, err = io.WriteString(f, "fixture")
				must(t, err)
			}
			must(t, zipw.Close())
			pkg, pin := update.PackageName, strings.Repeat("a", 64)
			if bad == "package" {
				pkg = "wrong.package"
			}
			if bad == "signature" {
				pin = strings.Repeat("b", 64)
			}
			write(t, filepath.Join(dir, "apksigner"), "#!/bin/sh\necho 'Signer #1 certificate SHA-256 digest: "+pin+"'\n")
			write(t, filepath.Join(dir, "aapt"), "#!/bin/sh\necho \"package: name='"+pkg+"' versionCode='7'\"\n")
			t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
			dev := &installer{code: 1}
			if bad == "downgrade" {
				dev.code = 8
			}
			m := update.New(update.Config{DataDir: dir, Store: st, Tasks: svc, Coordinator: slot{}, Source: apkSource{b.Bytes(), bad == "truncated"}, CertSHA256: strings.Repeat("a", 64), Installer: dev, Device: device.NewSimAdapter(device.SimConfig{})})
			must(t, m.Reconcile(t.Context()))
			if err := m.Apply(t.Context(), "apk", true); err == nil || dev.calls != 0 {
				t.Fatal("accepted", bad)
			}
			files, err := os.ReadDir(filepath.Join(dir, "apk-staging"))
			must(t, err)
			if len(files) != 0 {
				t.Fatal(files)
			}
		})
	}
}
func TestGate9DeployHealthRollback(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "binary")
	for _, file := range []string{"bili_daily.toml", "logs/history"} {
		write(t, filepath.Join(dir, file), "keep")
	}
	deploy := func(version, fail string) error {
		write(t, bin, version)
		cmd := exec.Command("bash", "../../deploy/deploy.sh")
		cmd.Env = append(os.Environ(), "LOCAL_STAGING_DIR="+dir, "VERSION="+version, "BINARY="+bin, "SIMULATE_HEALTH_FAILURE="+fail)
		out, err := cmd.CombinedOutput()
		if err != nil && !strings.Contains(string(out), "rolling back") {
			t.Fatalf("%s %v", out, err)
		}
		return err
	}
	must(t, deploy("first", "0"))
	if deploy("broken", "1") == nil {
		t.Fatal("expected health failure")
	}
	if read(t, filepath.Join(dir, "current/maa-ezgui")) != "first" {
		t.Fatal("binary not restored")
	}
	for _, file := range []string{"bili_daily.toml", "logs/history"} {
		if read(t, filepath.Join(dir, file)) != "keep" {
			t.Fatal(file)
		}
	}
}
