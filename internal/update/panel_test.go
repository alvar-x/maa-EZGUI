package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const panelELF = "\x7fELFtest"

func panelArchive(t *testing.T, name string, kind byte, data string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	for _, entry := range []struct {
		name string
		kind byte
		data string
	}{{"deploy/install.sh", tar.TypeReg, "ignored"}, {name, kind, data}} {
		h := &tar.Header{Name: entry.name, Typeflag: entry.kind, Size: int64(len(entry.data))}
		if entry.kind == tar.TypeSymlink || entry.kind == tar.TypeLink {
			h.Linkname = "deploy/install.sh"
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if entry.data != "" {
			if _, err := io.WriteString(tw, entry.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type panelGitHub struct {
	t               *testing.T
	repo, tag, sums string
	archive         []byte
	requests        []string
}

func (g *panelGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	url := r.URL.String()
	g.requests = append(g.requests, url)
	w := httptest.NewRecorder()
	base := "https://github.com/" + g.repo + "/releases/download/" + g.tag + "/"
	switch url {
	case "https://api.github.com/repos/" + g.repo + "/releases/latest":
		sums := ""
		if g.sums != "" {
			sums = fmt.Sprintf(`,{"name":"SHA256SUMS","browser_download_url":%q}`, base+"SHA256SUMS")
		}
		fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":%q,"size":%d}%s]}`, g.tag, panelAsset, base+panelAsset, len(g.archive), sums)
	case base + "SHA256SUMS":
		io.WriteString(w, g.sums)
	case base + panelAsset:
		w.Write(g.archive)
	default:
		g.t.Fatalf("unexpected request %s", url)
	}
	return w.Result(), nil
}
func panelFixture(t *testing.T) (*Manager, *panelGitHub) {
	t.Helper()
	t.Setenv("MAA_EZGUI_REPO", "")
	m, _, _ := fixture(t)
	g := &panelGitHub{t: t, repo: "alvar-x/maa-EZGUI", tag: "v2", archive: panelArchive(t, "maa-ezgui", tar.TypeReg, panelELF)}
	g.sums = fmt.Sprintf("%x  %s\n", sha256.Sum256(g.archive), panelAsset)
	m.PanelVersion = "v1"
	m.panelTransport = g
	return m, g
}
func TestPanelVersionOrdering(t *testing.T) {
	for _, tc := range []struct{ current, state string }{
		{"v0.1.0", "available"},
		{"v0.1.1", "available"},
		{"0.1.0-dev", "available"},
		{"v0.1.2-rc.1", "available"},
		{"0.1.2", "up_to_date"},
		{"v0.1.2", "up_to_date"},
		{"v0.1.10", "up_to_date"},
		{"v0.1.2-3-gabc123", "up_to_date"},
		{"v0.1.2-3-gabc123-dirty", "up_to_date"},
		{"v0.1.2-dirty", "up_to_date"},
	} {
		t.Run(tc.current, func(t *testing.T) {
			m, g := panelFixture(t)
			m.PanelVersion, g.tag = tc.current, "v0.1.2"
			if err := m.Check(t.Context(), "panel"); err != nil {
				t.Fatal(err)
			}
			if state := m.panelStatus(t.Context()).State; state != tc.state {
				t.Fatalf("got %s, want %s", state, tc.state)
			}
			if tc.state == "up_to_date" {
				if err := m.Apply(t.Context(), "panel", true); err != nil || len(g.requests) != 1 {
					t.Fatal(err, g.requests)
				}
			}
		})
	}
}

func TestPanelHelperRequiresSystemdRunOnHelperPath(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "panel-update")
	if err := os.WriteFile(helper, []byte("#!/bin/sh"), 0755); err != nil {
		t.Fatal(err)
	}
	if problem := panelHelperProblem(helper, dir); !strings.Contains(problem, "systemd-run") {
		t.Fatal(problem)
	}
	if err := os.WriteFile(filepath.Join(dir, "systemd-run"), []byte("#!/bin/sh"), 0755); err != nil {
		t.Fatal(err)
	}
	if problem := panelHelperProblem(helper, t.TempDir(), dir); problem != "" {
		t.Fatal(problem)
	}
}

func TestPanelDiscovery(t *testing.T) {
	m, g := panelFixture(t)
	ctx := t.Context()
	if err := m.Check(ctx, "panel"); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Status(ctx)
	p := snap.Panel
	if err != nil || p.State != "available" || p.CurrentVersion != "v1" || p.LatestVersion != "v2" || p.HelperAvailable || p.AutoUpdate || !strings.Contains(p.Message, "install.sh") || p.ReleaseURL != "https://github.com/alvar-x/maa-EZGUI/releases/tag/v2" {
		t.Fatal(p, err)
	}
	if err = m.Apply(ctx, "panel", true); err == nil || len(g.requests) != 2 {
		t.Fatal(err, g.requests)
	}
	g.repo = "Another-Owner/custom.release"
	t.Setenv("MAA_EZGUI_REPO", g.repo)
	g.tag = "v1"
	if err = m.Check(ctx, "panel"); err != nil || m.panelStatus(ctx).State != "up_to_date" || len(g.requests) != 3 {
		t.Fatal(err, g.requests)
	}
	t.Setenv("MAA_EZGUI_REPO", "owner/repo?secret")
	if err = m.Check(ctx, "panel"); err == nil || len(g.requests) != 3 {
		t.Fatal(err, g.requests)
	}
}

type panelEvents struct{ progress bool }

func (events *panelEvents) Publish(name string, payload any) {
	if name == "update.status_changed" {
		p := payload.(UpdateStatusSnapshot).Panel
		if p.State == "downloading" && p.Progress != nil && p.Progress.Percent == 100 {
			events.progress = true
		}
	}
}

func TestPanelSharedTickAndIdleGate(t *testing.T) {
	m, g := panelFixture(t)
	ctx := t.Context()
	events := &panelEvents{}
	m.Publisher = events
	slot := &testSlot{busy: true}
	m.Coordinator = slot
	var applied string
	m.panelHelper = func(_ context.Context, v string) error { applied = v; return nil }
	m.Tick(ctx)
	if len(g.requests) != 0 {
		t.Fatal("panel enabled by default")
	}
	if err := m.Store.SetSetting(ctx, "panel.settings", `{"maaAutoUpdate":false,"apkAutoUpdate":false,"panelAutoUpdate":true}`); err != nil {
		t.Fatal(err)
	}
	m.Tick(ctx)
	if p := m.panelStatus(ctx); p.State != "waiting_idle" || !p.AutoUpdate || !events.progress || applied != "" || len(g.requests) != 3 {
		t.Fatal(p, applied, g.requests)
	}
	dir := filepath.Join(m.DataDir, "updates", "panel", "v2")
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	for name, want := range map[string]string{"maa-ezgui": panelELF, "maa-ezgui.sha256": fmt.Sprintf("%x  maa-ezgui\n", sha256.Sum256([]byte(panelELF)))} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != want {
			t.Fatal(string(data), err)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, "maa-ezgui")); err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}
	if err = m.Apply(ctx, "panel", true); err != nil || applied != "" {
		t.Fatal(applied, err)
	}
	slot.busy = false
	m.Tick(ctx)
	if applied != "v2" || len(g.requests) != 5 || m.panelStatus(ctx).State != "applying" {
		t.Fatal(applied, g.requests)
	}
	// A failed readiness probe would start v1 again with the same database.
	m2 := New(m.Config)
	m2.panelTransport = g
	m2.panelHelper = func(context.Context, string) error { t.Fatal("automatic rollback loop"); return nil }
	m2.Tick(ctx)
	if m2.panelStatus(ctx).State != "available" {
		t.Fatal(m2.panelStatus(ctx))
	}
}

func TestPanelRejectsInvalidUpdates(t *testing.T) {
	for _, name := range []string{"missing", "unmatched", "invalid", "duplicate", "mismatch", "symlink", "hardlink", "traversal", "non-elf", "invalid-tag"} {
		t.Run(name, func(t *testing.T) {
			m, g := panelFixture(t)
			m.panelHelper = func(context.Context, string) error { t.Fatal("unverified release applied"); return nil }
			switch name {
			case "missing":
				g.sums = ""
			case "unmatched":
				g.sums = strings.ReplaceAll(g.sums, panelAsset, "other-"+panelAsset)
			case "invalid":
				g.sums = "z" + g.sums[1:]
			case "duplicate":
				g.sums += g.sums
			case "mismatch":
				g.sums = strings.Repeat("0", 64) + g.sums[64:]
			case "invalid-tag":
				g.tag = "../v2"
			default:
				switch name {
				case "symlink":
					g.archive = panelArchive(t, "maa-ezgui", tar.TypeSymlink, "")
				case "hardlink":
					g.archive = panelArchive(t, "maa-ezgui", tar.TypeLink, "")
				case "traversal":
					g.archive = panelArchive(t, "../maa-ezgui", tar.TypeReg, panelELF)
				case "non-elf":
					g.archive = panelArchive(t, "maa-ezgui", tar.TypeReg, "#!/bin/sh")
				}
				g.sums = fmt.Sprintf("%x  %s\n", sha256.Sum256(g.archive), panelAsset)
			}
			if err := m.Apply(t.Context(), "panel", true); err == nil || m.panelStatus(t.Context()).State != "failed" {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(m.DataDir, "updates", "panel", "v2")); !os.IsNotExist(err) {
				t.Fatal("invalid staged release", err)
			}
		})
	}
}

func TestPanelHelperRejectsUnsafeVersions(t *testing.T) {
	for _, v := range []string{"", "..", "-v1", "a/b", "a b", "a\n", strings.Repeat("a", 65)} {
		if panelVersionPattern.MatchString(v) || runPanelHelper(t.Context(), v) == nil {
			t.Fatal(v)
		}
	}
}

func TestPanelUsesConfiguredProxy(t *testing.T) {
	m, _, _ := fixture(t)
	t.Setenv("MAA_EZGUI_REPO", "")
	requests := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Method + " " + r.Host
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	if err := m.Store.SetSetting(t.Context(), "panel.settings", fmt.Sprintf(`{"updateProxyUrl":%q}`, proxy.URL)); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(t.Context(), "panel"); err == nil || strings.Contains(err.Error(), proxy.URL) {
		t.Fatal(err)
	}
	select {
	case got := <-requests:
		if got != "CONNECT api.github.com:443" {
			t.Fatal(got)
		}
	default:
		t.Fatal("configured proxy bypassed")
	}
}

func TestPanelOversizedEntry(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, panelAsset)
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	// Only the header is needed. The size must be rejected before reading a body.
	if err := tar.NewWriter(gz).WriteHeader(&tar.Header{Name: "maa-ezgui", Size: maxPanelSize + 1, Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(gz.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	if err = extractPanel(archive, dir); err == nil || !strings.Contains(err.Error(), "不安全") {
		t.Fatal(err)
	}
}
