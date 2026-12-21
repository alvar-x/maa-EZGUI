package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

type file struct {
	fs.FileInfo
	mode fs.FileMode
	uid  uint32
}

func (f file) Mode() fs.FileMode { return f.mode }
func (f file) Sys() any          { return &syscall.Stat_t{Uid: f.uid} }

const private = "PRIVATE_SENTINEL"

func fixture() (Config, probes) {
	cfg := Config{
		DataDir: "/state/" + private, ComposeDir: "/stacks/" + private, MAABinary: "/bin/" + private,
		ListenAddr: "0.0.0.0:8088", ADBAddr: "127.0.0.1:5555",
		ScreenUpstream: "http://" + private + ":" + private + "@127.0.0.1:8000/?key=" + private,
	}
	return cfg, probes{
		os: "linux", arch: "amd64", memfd: func() bool { return true },
		read: func(path string) ([]byte, error) {
			switch path {
			case "/proc/sys/kernel/osrelease":
				return []byte("6.8.0-" + private), nil
			case "/proc/filesystems":
				return []byte("nodev\tbinder\n"), nil
			case "/proc/net/tcp":
				return []byte("0: 0100007F:15B3 00000000:0000 0A\n"), nil
			case "/proc/net/tcp6":
				return nil, nil
			}
			return nil, fs.ErrNotExist
		},
		stat: func(path string) (fs.FileInfo, error) {
			switch {
			case strings.HasPrefix(path, "/dev/binderfs/"):
				return file{mode: fs.ModeDevice | fs.ModeCharDevice}, nil
			case path == "/etc/sudoers.d/maa-ezgui":
				return file{mode: 0440}, nil
			default:
				return file{mode: 0755}, nil
			}
		},
		free:       func(string) (uint64, error) { return 5 << 30, nil },
		link:       func(string) (string, error) { return "releases/v1.2.3", nil },
		executable: func(string) bool { return true },
		run: func(_ context.Context, name string, args ...string) (string, bool) {
			switch name {
			case "systemd-detect-virt":
				return "lxc\n", true
			case "id":
				return "maa-ezgui dockerless\n", true
			case "docker":
				return "Docker version 28.1.0, build " + private, true
			case "adb":
				return "Android Debug Bridge version 1.0.41\nInstalled as " + private, true
			default:
				return "maa-cli 1.2.3\n" + private, true
			}
		},
		tcp:    func(context.Context, string) bool { return true },
		health: func(context.Context, string, string) bool { return true },
	}
}

func require(t *testing.T, r Report, id, status string) Check {
	t.Helper()
	for _, c := range r {
		if c.ID == id {
			if c.Status != status {
				t.Fatalf("%s: got %v, want %s", id, c, status)
			}
			return c
		}
	}
	t.Fatalf("missing %s", id)
	return Check{}
}

func TestHealthyHost(t *testing.T) {
	cfg, p := fixture()
	var addresses, paths []string
	p.tcp = func(_ context.Context, addr string) bool { addresses = append(addresses, addr); return true }
	p.health = func(_ context.Context, addr, path string) bool { paths = append(paths, addr+"/"+path); return true }
	r := inspect(t.Context(), cfg, p)
	if r.Failed() {
		t.Fatal(r)
	}
	seen := map[string]bool{}
	categories := map[string]bool{}
	for _, c := range r {
		if seen[c.ID] || c.ID == "" || c.Category == "" || c.Summary == "" || c.Status != pass {
			t.Fatal(c)
		}
		seen[c.ID] = true
		categories[c.Category] = true
	}
	if len(categories) != 8 {
		t.Fatal(categories)
	}
	if !reflect.DeepEqual(addresses, []string{"127.0.0.1:8088", "127.0.0.1:5555", "127.0.0.1:8000"}) ||
		!reflect.DeepEqual(paths, []string{"127.0.0.1:8088/live", "127.0.0.1:8088/ready"}) {
		t.Fatal(addresses, paths)
	}
	for id, detail := range map[string]string{"docker": "28.1.0", "adb": "1.0.41", "maa.cli": "1.2.3", "maa.bundle": "releases/v1.2.3"} {
		if require(t, r, id, pass).Detail != detail {
			t.Error(id)
		}
	}
}

func TestConfiguredRedroidImage(t *testing.T) {
	cfg, p := fixture()
	p.arch = "arm64"
	const image = "redroid/redroid:13.0.0-latest"
	read, run := p.read, p.run
	p.read = func(path string) ([]byte, error) {
		if path == cfg.ComposeDir+"/.env" {
			return []byte("SECRET=" + private + "\nREDROID_IMAGE=old\nexport REDROID_IMAGE = '" + image + "' # native\n"), nil
		}
		return read(path)
	}
	var images []string
	p.run = func(ctx context.Context, name string, args ...string) (string, bool) {
		if name == "docker" && args[0] == "image" {
			images = append(images, args[len(args)-1])
		}
		return run(ctx, name, args...)
	}
	r := inspect(t.Context(), cfg, p)
	require(t, r, "helper.panel-update", pass)
	require(t, r, "redroid.image", pass)
	if len(images) != 2 || images[0] != image {
		t.Fatal(images)
	}
}

func TestMemfdProbe(t *testing.T) {
	cfg, p := fixture()
	p.memfd = func() bool { return false }
	require(t, inspect(t.Context(), cfg, p), "memfd", warn)
	p.memfd = func() bool { return true }
	require(t, inspect(t.Context(), cfg, p), "memfd", pass)
}

func TestBinder(t *testing.T) {
	for _, tc := range []struct{ base, status string }{{"/dev/binderfs/", pass}, {"/dev/", pass}, {"", fail}} {
		cfg, p := fixture()
		stat := p.stat
		p.stat = func(path string) (fs.FileInfo, error) {
			if strings.HasSuffix(path, "binder") {
				if tc.base != "" && strings.TrimPrefix(path, tc.base) == "binder" {
					return file{mode: fs.ModeCharDevice}, nil
				}
				return file{mode: fs.ModeDir}, nil
			}
			return stat(path)
		}
		p.read = func(string) ([]byte, error) { return []byte("nodev\tunrelated"), nil }
		r := inspect(t.Context(), cfg, p)
		require(t, r, "binderfs", warn)
		c := require(t, r, "binder", tc.status)
		if tc.status == pass && c.Summary != tc.base+"binder" || tc.status == fail && c.Hint == "" {
			t.Fatal(c)
		}
		require(t, r, "vndbinder", fail)
	}
}

func TestRestrictedDaemonAndSleepingDevice(t *testing.T) {
	cfg, p := fixture()
	run := p.run
	p.run = func(ctx context.Context, name string, args ...string) (string, bool) {
		if name == "docker" {
			switch args[0] {
			case "info":
				return private, false
			case "image", "container":
				t.Fatal("inspect after denied daemon access")
			}
		}
		if name == "adb" && strings.Join(args, " ") != "version" {
			t.Fatal("unexpected adb operation")
		}
		return run(ctx, name, args...)
	}
	p.tcp = func(context.Context, string) bool { return false }
	p.health = func(context.Context, string, string) bool { t.Fatal("health request without listener"); return false }
	p.executable = func(name string) bool { return name != "apksigner" && name != "aapt" }
	r := inspect(t.Context(), cfg, p)
	if r.Failed() {
		t.Fatal(r)
	}
	for _, id := range []string{"port.panel", "port.adb", "port.screen", "aapt", "apksigner"} {
		require(t, r, id, warn)
	}
	if !strings.Contains(require(t, r, "docker.daemon", warn).Hint, "/opt/maa-ezgui/helpers/docker") {
		t.Fatal("missing helper advice")
	}
}

func TestWildcardListenersAndHealth(t *testing.T) {
	cfg, p := fixture()
	read := p.read
	p.read = func(path string) ([]byte, error) {
		switch path {
		case "/proc/net/tcp":
			return []byte("0: 00000000:15B3 0:0 0A\n1: 0100007F:15B3 0:0 0A\n2: 00000000:1F98 0:0 01"), nil
		case "/proc/net/tcp6":
			return []byte("bad line\n0: 00000000000000000000000000000000:1F40 0:0 0A"), nil
		}
		return read(path)
	}
	p.health = func(_ context.Context, _, path string) bool { return path == "live" }
	r := inspect(t.Context(), cfg, p)
	for _, id := range []string{"port.adb", "port.screen"} {
		if !strings.Contains(require(t, r, id, warn).Summary, "Wildcard") {
			t.Error(id)
		}
	}
	require(t, r, "port.panel", pass)
	require(t, r, "health.live", pass)
	require(t, r, "health.ready", fail)
	if !r.Failed() {
		t.Fatal("readiness failure ignored")
	}
}

func TestSecurityAndCoreTools(t *testing.T) {
	cfg, p := fixture()
	p.run = func(_ context.Context, name string, args ...string) (string, bool) {
		if name == "id" {
			return "docker maa-ezgui\n", true
		}
		return private, false
	}
	p.stat = func(path string) (fs.FileInfo, error) {
		if path == "/etc/sudoers.d/maa-ezgui" {
			return file{mode: 0440, uid: 1}, nil
		}
		return file{mode: 0775}, nil
	}
	r := inspect(t.Context(), cfg, p)
	for _, id := range []string{"service.user", "helper", "helper.panel-update", "sudoers", "adb", "docker", "docker.compose"} {
		require(t, r, id, fail)
	}
	if !r.Failed() {
		t.Fatal("missing nonzero status")
	}
}

func TestDiskThresholdsAndParents(t *testing.T) {
	const gib = 1 << 30
	for _, tc := range []struct {
		n      uint64
		status string
	}{{0, fail}, {3*gib/2 - 1, fail}, {3 * gib / 2, warn}, {5*gib - 1, warn}, {5 * gib, pass}} {
		cfg, p := fixture()
		p.free = func(path string) (uint64, error) {
			switch path {
			case cfg.DataDir, cfg.ComposeDir:
				return 0, fs.ErrNotExist
			case "/state", "/stacks":
				return tc.n, nil
			default:
				t.Fatalf("unexpected ancestor")
				return 0, nil
			}
		}
		r := inspect(t.Context(), cfg, p)
		for _, id := range []string{"disk.data", "disk.compose"} {
			require(t, r, id, tc.status)
		}
		if r.Failed() != (tc.status == fail) {
			t.Fatal(tc)
		}
	}
}

func TestShareableReports(t *testing.T) {
	cfg, p := fixture()
	p.link = func(string) (string, error) { return "releases/" + private, nil }
	p.free = func(string) (uint64, error) { return 0, errors.New(private) }
	p.run = func(context.Context, string, ...string) (string, bool) {
		return "https://" + private + ":" + private + "@example.invalid\n```", true
	}
	r := inspect(t.Context(), cfg, p)
	for _, format := range []string{"text", "markdown", "json"} {
		var b bytes.Buffer
		if err := r.Write(&b, format); err != nil {
			t.Fatal(err)
		}
		s := b.String()
		for _, bad := range []string{private, "example.invalid", "https://", "/state/", "/stacks/"} {
			if strings.Contains(s, bad) {
				t.Fatalf("private input in %s", format)
			}
		}
		switch format {
		case "json":
			var parsed Report
			if err := json.Unmarshal(b.Bytes(), &parsed); err != nil || !reflect.DeepEqual(r, parsed) {
				t.Fatal("JSON round trip failed", err)
			}
		case "markdown":
			if !strings.HasPrefix(s, "### maa-ezgui doctor\n\n```text\n") || !strings.HasSuffix(s, "```\n") || strings.Count(s, "```") != 2 {
				t.Fatal("invalid fence")
			}
		case "text":
			if !strings.Contains(s, "[Host]") || strings.Contains(s, "```") {
				t.Fatal("invalid text report")
			}
		}
	}
	if r.Write(&bytes.Buffer{}, "other") == nil {
		t.Fatal("accepted unsupported format")
	}
}

func TestPanelProbesUseOnlyReadOnlyHelper(t *testing.T) {
	cfg, p := fixture()
	cfg.Panel = true
	p.tcp = func(context.Context, string) bool { t.Fatal("unexpected network probe"); return false }
	p.run = func(_ context.Context, name string, args ...string) (string, bool) {
		switch name + " " + strings.Join(args, " ") {
		case "/opt/maa-ezgui/helpers/docker compose --profile web ps --services --status running",
			"/opt/maa-ezgui/helpers/docker check-redroid-image", cfg.MAABinary + " --version":
			return "", true
		default:
			t.Fatalf("unexpected command %q %q", name, args)
			return "", false
		}
	}
	r := inspect(t.Context(), cfg, p)
	for _, id := range []string{"docker.daemon", "redroid.image", "maa.resources"} {
		require(t, r, id, pass)
	}
}
