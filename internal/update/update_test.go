package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/device"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

type testSlot struct{ busy bool }

func (s *testSlot) AcquireUpdateSlot(context.Context, string) (func(), error) {
	if s.busy {
		return nil, store.ErrConflict
	}
	return func() {}, nil
}
func fixture(t *testing.T) (*Manager, *SimUpdateSource, *time.Time) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewService(st, reg, task.NewCompiler(reg))
	if err := svc.SeedDefaults(t.Context()); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	source := &SimUpdateSource{}
	m := New(Config{DataDir: t.TempDir(), Store: st, Tasks: svc, Coordinator: &testSlot{}, Source: source, Device: device.NewSimAdapter(device.SimConfig{}), Now: func() time.Time { return now }})
	if err := m.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	return m, source, &now
}

type downloadSpy struct {
	Source
	opens int
}

func (s *downloadSpy) Open(context.Context, string, Manifest) (io.ReadCloser, error) {
	s.opens++
	return nil, errors.New("unexpected download")
}

func TestMissingPrerequisitesSkipDownloads(t *testing.T) {
	m, source, now := fixture(t)
	spy := &downloadSpy{Source: source}
	m.Source = spy
	m.SystemBinary = filepath.Join(t.TempDir(), "missing-maa")
	m.Verifier = AndroidVerifier{}
	ctx := t.Context()
	m.Tick(ctx)
	*now = now.Add(2 * time.Hour)
	m.Tick(ctx)
	for _, kind := range []string{"maa", "apk"} {
		c, err := m.Store.LatestUpdate(ctx, kind)
		if err != nil || c.Status != "observing" || c.EligibleAt > now.UnixMilli() {
			t.Fatal(kind, c, err)
		}
	}
	for _, pin := range []string{"", "invalid"} {
		m.Verifier = AndroidVerifier{CertSHA256: pin}
		if err := m.Apply(ctx, "apk", true); err == nil || !strings.Contains(err.Error(), "MAA_EZGUI_APK_CERT_SHA256") {
			t.Fatal(err)
		}
	}
	if spy.opens != 0 {
		t.Fatalf("opened %d downloads", spy.opens)
	}
	m.Source = source
	m.Verifier = simVerifier{}
	m.Tick(ctx)
	for _, kind := range []string{"maa", "apk"} {
		if c, err := m.Store.LatestUpdate(ctx, kind); err != nil || c.Status != "active" {
			t.Fatal(kind, c, err)
		}
	}
}

func TestDelayedActivationRollbackRetention(t *testing.T) {
	m, source, now := fixture(t)
	ctx := t.Context()
	m.Tick(ctx)
	v, err := m.Status(ctx)
	if err != nil || v.MAA.Status != "observing" || v.APK.Status != "observing" || v.MAA.Candidate.EligibleAt-v.MAA.Candidate.FirstSeenAt != 3600000 {
		t.Fatal(v, err)
	}
	*now = now.Add(59 * time.Minute)
	m.Tick(ctx)
	if files, err := os.ReadDir(filepath.Join(m.DataDir, "apk-staging")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	*now = now.Add(time.Minute)
	m.Tick(ctx)
	v, err = m.Status(ctx)
	if err != nil || v.MAA.Status != "active" || v.APK.Status != "active" || v.APK.InstalledVersionCode != 2 {
		t.Fatalf("%+v %v", v, err)
	}
	for _, version := range []string{"v2", "v3"} {
		*now = now.Add(time.Hour)
		source.Version = version
		if err := m.Check(ctx, "maa"); err != nil {
			t.Fatal(err)
		}
		if err := m.Apply(ctx, "maa", true); err != nil {
			t.Fatal(err)
		}
	}
	if files, err := os.ReadDir(filepath.Join(m.root(), "releases")); err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	if err := m.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Hour)
	m.Tick(ctx)
	v, err = m.Status(ctx)
	if err != nil || v.MAA.CurrentVersion != "v2" || v.MAA.Status != "rolled_back" || len(v.MAA.SkippedVersions) != 1 {
		t.Fatal(v, err)
	}
}
func TestOfficialRedirectPolicies(t *testing.T) {
	request := func(raw string) *http.Request {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Request{URL: u}
	}
	api := request("https://api.github.com/releases/latest")
	asset := request("https://github.com/releases/download/v1/SHA256SUMS")
	for _, tc := range []struct {
		raw                                                         string
		apkMetadata, apkFile, maaMetadata, panelMetadata, panelFile bool
	}{
		{"https://line1-h5-pc-api.biligame.com:443/", true, true, false, false, false},
		{"https://pkg.biligame.com/", false, true, false, false, false},
		{"https://game.cdn.BILIGAME.net:443/", false, true, false, false, false},
		{"https://a.hdslb.com/", false, true, false, false, false},
		{"https://dl.hypergryph.com/", false, true, false, false, false},
		{"https://api.maa.plus/", false, false, true, false, false},
		{"https://api.github.com:443/", false, false, true, true, false},
		{"https://github.com/", false, false, true, false, true},
		{"https://new.cdn.githubusercontent.com:443/", false, false, false, false, true},
		{"https://release-assets.githubusercontent.com/", false, false, false, false, true},
		{"https://user@api.github.com/", false, false, false, false, false},
		{"https://github.com:444/", false, false, false, false, false},
		{"http://github.com/", false, false, false, false, false},
		{"https://fakegithubusercontent.com/", false, false, false, false, false},
		{"https://githubusercontent.com.evil.invalid/", false, false, false, false, false},
		{"https://x.akamaized.net/", false, false, false, false, false},
		{"https://fakebiligame.net/", false, false, false, false, false},
		{"https://biligame.com.evil.invalid/", false, false, false, false, false},
		{"https://cdn.hdslb.com:444/", false, false, false, false, false},
		{"https://user@dl.hypergryph.com/", false, false, false, false, false},
	} {
		r := request(tc.raw)
		if allowedAPKMetadata(r.URL, "") != tc.apkMetadata || allowedAPK(r.URL, "") != tc.apkFile ||
			(maaMetadataRedirect(r, []*http.Request{api}) == nil) != tc.maaMetadata ||
			(panelRedirect(r, []*http.Request{api}) == nil) != tc.panelMetadata ||
			(panelRedirect(r, []*http.Request{asset}) == nil) != tc.panelFile {
			t.Errorf("unexpected redirect policy for %s", tc.raw)
		}
	}
	via := []*http.Request{api, api, api, api, api}
	if panelRedirect(api, via) == nil || maaMetadataRedirect(api, via) == nil {
		t.Fatal("excess redirects allowed")
	}
}

func TestAPKRedirectAndCleanup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "http://127.0.0.1/secret", 302) }))
	defer server.Close()
	for _, u := range []string{server.URL, "https://pkg.biligame.com.fake.invalid/", "http://pkg.biligame.com/", "https://127.0.0.1/"} {
		if _, err := openAPK(t.Context(), u, server.URL); err == nil {
			t.Fatal(u)
		}
	}
	m, _, _ := fixture(t)
	m.Coordinator = &testSlot{busy: true}
	if err := m.Apply(t.Context(), "apk", true); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(filepath.Join(m.DataDir, "apk-staging")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}

func TestBusyMAAStagesAndDisabledAutoWaits(t *testing.T) {
	m, _, now := fixture(t)
	ctx := t.Context()
	busy := &testSlot{busy: true}
	m.Coordinator = busy
	if err := m.Apply(ctx, "maa", true); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	status, err := m.Status(ctx)
	if err != nil || status.MAA.Status != "ready" || status.MAA.CurrentVersion != "system" {
		t.Fatal(status, err)
	}
	busy.busy = false
	if err := m.Store.SetSetting(ctx, "panel.settings", `{"maaAutoUpdate":false,"apkAutoUpdate":false}`); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Hour)
	m.Tick(ctx)
	if id, err := m.current(); err != nil || id != "system" {
		t.Fatal(id, err)
	}
	if err := m.Apply(ctx, "maa", true); err != nil {
		t.Fatal(err)
	}
	if id, err := m.current(); err != nil || id != status.MAA.Candidate.ID {
		t.Fatal(id, err)
	}
}
func TestStartupClearsTemporaryFiles(t *testing.T) {
	m, _, _ := fixture(t)
	for _, name := range []string{"maa/current.new", "maa/staging/broken", "apk-staging/broken.part", "apk-staging/broken.apk"} {
		if err := os.WriteFile(filepath.Join(m.DataDir, name), []byte("stale"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"maa/current.new", "maa/staging/broken", "apk-staging/broken.part", "apk-staging/broken.apk"} {
		if _, err := os.Stat(filepath.Join(m.DataDir, name)); !os.IsNotExist(err) {
			t.Fatal(name, err)
		}
	}
}

func TestValidBundleRejectsIntermediateSymlinks(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "maa"), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"data/lib", "data/resource", "cache"} {
		if err := os.MkdirAll(filepath.Join(dir, p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "bin")); err != nil {
		t.Fatal(err)
	}
	if validBundle(dir) {
		t.Fatal("validBundle must reject symlinked intermediate bin/ directory")
	}
}

type manifestSource struct {
	*SimUpdateSource
	url string
}

func (s manifestSource) Discover(ctx context.Context, kind string) (Manifest, error) {
	v, err := s.SimUpdateSource.Discover(ctx, kind)
	v.URL = s.url
	return v, err
}

func TestCheckRejectsInvalidManifestURL(t *testing.T) {
	m, sim, _ := fixture(t)
	for _, raw := range []string{"", "http://[::1", "https:///archive", "file:///tmp/archive", "ftp://example.org/archive"} {
		m.Source = manifestSource{sim, raw}
		if err := m.Check(t.Context(), "maa"); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	if _, err := m.Store.LatestUpdate(t.Context(), "maa"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bad manifest was staged: %v", err)
	}
}

func TestCustomManifestOptIn(t *testing.T) {
	for _, kind := range []string{"maa", "apk"} {
		for _, source := range []Source{
			HTTPSource{},
			OfficialSource{HTTPSource: HTTPSource{MAAURL: "http://localhost/custom", APKURL: "http://localhost/custom"}},
		} {
			if _, err := source.Discover(t.Context(), kind); err == nil || !strings.Contains(err.Error(), "HTTPS") {
				t.Fatalf("%T %s: custom manifest validation was bypassed: %v", source, kind, err)
			}
		}
	}
}

func TestBilibiliDiscoveryAndInstall(t *testing.T) {
	m, sim, _ := fixture(t)
	ctx := t.Context()
	sim.VersionCode = 220
	payload := sim.payload("apk")
	digest := fmt.Sprintf("%x", md5.Sum(payload))
	const apkPath = "/games/mrfz_2.8.01_24_20261124_111602_79cf6.apk"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "maa-EZGUI/0.1.3" {
			t.Errorf("unexpected APK User-Agent %q", r.UserAgent())
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.RequestURI() {
		case "/game/detail/gameinfo?game_base_id=101772":
			fmt.Fprintf(w, `{"code":0,"data":{"title":"明日方舟","android_pkg_name":%q,"android_pkg_ver":220,"android_download_link":%q,"android_pkg_size":%d,"android_sign":%q}}`,
				PackageName, "http://"+r.Host+apkPath, len(payload), strings.ToUpper(digest))
		case apkPath:
			http.Redirect(w, r, "/cdn/game.apk", http.StatusFound)
		case "/cdn/game.apk":
			w.Write(payload)
		default:
			t.Errorf("unexpected request: %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	// Neither environment nor panel proxies should see Bilibili requests.
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	if err := m.Store.SetSetting(ctx, "panel.settings", `{"updateProxyUrl":"http://127.0.0.1:1"}`); err != nil {
		t.Fatal(err)
	}
	m.Source = OfficialSource{PanelVersion: "v0.1.3", Store: m.Store, testOrigin: server.URL}
	if err := m.Check(ctx, "apk"); err != nil {
		t.Fatal(err)
	}
	s, err := m.Status(ctx)
	if err != nil || s.APK.Status != "observing" || s.APK.InstalledVersionCode != 1 || s.APK.Candidate.IdentityHash != "md5:"+digest {
		t.Fatal(s, err)
	}
	var v Manifest
	if err := json.Unmarshal([]byte(s.APK.Candidate.Manifest), &v); err != nil || v.Version != "2.8.01" || v.VersionCode != 220 || v.URL != server.URL+apkPath || v.MD5 != digest || v.SHA256 != "" {
		t.Fatal(v, err)
	}
	for _, change := range []func(*Manifest){
		func(x *Manifest) { x.MD5 = strings.Repeat("0", 32) },
		func(x *Manifest) { x.Size-- },
		func(x *Manifest) { x.Size++ },
		func(x *Manifest) { x.SHA256 = strings.Repeat("0", 64) },
		func(x *Manifest) { x.SHA256 = "invalid" },
	} {
		bad := v
		change(&bad)
		if err := m.download(ctx, "apk", bad, filepath.Join(t.TempDir(), "test")); err == nil {
			t.Errorf("accepted invalid digest/size: %+v", bad)
		}
	}
	if err := m.Apply(ctx, "apk", true); err != nil {
		t.Fatal(err)
	}
	s, err = m.Status(ctx)
	if err != nil || s.APK.Status != "active" || s.APK.InstalledVersionCode != 220 {
		t.Fatal(s, err)
	}
}

type probeInstaller struct {
	APKInstaller
	code int64
	err  error
}

func (i *probeInstaller) Installed(ctx context.Context) (int64, string, error) {
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Second {
		return 0, "", errors.New("missing short probe timeout")
	}
	return i.code, fmt.Sprintf("installed-%d", i.code), i.err
}

func TestAPKCheckInstalledAndOffline(t *testing.T) {
	m, _, _ := fixture(t)
	ctx := t.Context()
	probe := &probeInstaller{err: errors.New("offline")}
	m.Installer = probe
	for _, code := range []int64{0, 2, 3, 1} {
		if code > 0 {
			probe.err = nil
		}
		probe.code = code
		if err := m.Check(ctx, "apk"); err != nil {
			t.Fatal(err)
		}
		s, err := m.Status(ctx)
		want := "observing"
		if code >= 2 {
			want = "active"
		}
		if err != nil || s.APK.Status != want || s.APK.InstalledVersionCode != code || code > 0 && s.APK.InstalledVersionName != fmt.Sprintf("installed-%d", code) {
			t.Fatal(s, err)
		}
	}
}

func TestAPKOfflineCacheCannotAuthorizeApply(t *testing.T) {
	ctx := t.Context()
	m, source, now := fixture(t)
	spy := &downloadSpy{Source: source}
	m.Source = spy
	probe := &probeInstaller{code: 2}
	m.Installer = probe
	if err := m.Check(ctx, "apk"); err != nil {
		t.Fatal(err)
	}
	probe.err = errors.New("offline")
	if err := m.Apply(ctx, "apk", true); !errors.Is(err, errAPKUnknown) {
		t.Fatalf("manual apply trusted cached active state: %v", err)
	}
	snap, err := m.Status(ctx)
	if err != nil || snap.APK.Status != "active" || snap.APK.ProbeState != domain.APKUnknown || snap.APK.InstalledVersionCode != 2 {
		t.Fatal(snap.APK, err)
	}
	source.VersionCode = 3
	*now = now.Add(time.Minute)
	if err := m.Check(ctx, "apk"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Hour)
	if err := m.Store.SetSetting(ctx, "panel.settings", `{"maaAutoUpdate":false,"apkAutoUpdate":true}`); err != nil {
		t.Fatal(err)
	}
	m.Tick(ctx)
	if err := m.Apply(ctx, "apk", false); err != nil {
		t.Fatal(err)
	}
	snap, err = m.Status(ctx)
	if err != nil || snap.APK.Status != "observing" || snap.APK.ProbeState != domain.APKUnknown ||
		snap.APK.InstalledVersionCode != 2 || spy.opens != 0 {
		t.Fatal(snap.APK, spy.opens, err)
	}
}

type apkLease struct {
	onAcquire func()
	held      bool
}

func (s *apkLease) AcquireUpdateSlot(context.Context, string) (func(), error) {
	s.held = true
	s.onAcquire()
	return func() { s.held = false }, nil
}

type updateIncidents struct{ count int }

func (i *updateIncidents) Collect(context.Context, domain.IncidentCollectRequest) (*domain.Incident, error) {
	i.count++
	return nil, nil
}

func TestAPKAbsentAfterLeaseDefersUntilManualInstall(t *testing.T) {
	ctx := t.Context()
	m, _, now := fixture(t)
	incidents := &updateIncidents{}
	m.Collector = incidents
	acquired := 0
	slot := &apkLease{onAcquire: func() {
		acquired++
		if err := m.Store.SetSetting(ctx, "sim.installed", "0"); err != nil {
			t.Fatal(err)
		}
	}}
	m.Coordinator = slot
	if err := m.Check(ctx, "apk"); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Hour)
	if err := m.Apply(ctx, "apk", false); err != nil {
		t.Fatal(err)
	}
	snap, err := m.Status(ctx)
	if err != nil || acquired != 1 || slot.held || incidents.count != 0 || snap.APK.Status != "observing" ||
		snap.APK.ProbeState != domain.APKAbsent || snap.APK.LastError != "" || snap.APK.Progress != nil {
		t.Fatal(snap.APK, acquired, slot.held, incidents.count, err)
	}
	if files, err := os.ReadDir(filepath.Join(m.DataDir, "apk-staging")); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if err := m.Apply(ctx, "apk", true); err != nil {
		t.Fatal(err)
	}
	snap, err = m.Status(ctx)
	if err != nil || snap.APK.Status != "active" || snap.APK.ProbeState != domain.APKInstalled ||
		snap.APK.InstalledVersionCode != 2 || incidents.count != 0 || slot.held {
		t.Fatal(snap.APK, incidents.count, slot.held, err)
	}
}

func TestBilibiliMetadataValidation(t *testing.T) {
	const good = `{"code":0,"data":{"android_pkg_name":"com.hypergryph.arknights.bilibili","android_pkg_ver":220,"android_download_link":"https://pkg.biligame.com/app.apk","android_pkg_size":2025417108,"android_sign":"cedc7ac14840d6c6f38569007835048f"}}`
	for _, tc := range []struct{ from, to string }{
		{"", ""}, {"code\":0", "code\":-1"}, {PackageName, "other"}, {":220", ":0"}, {"2025417108", "8589934593"}, {"2025417108", "0"},
		{"cedc", "xx00"}, {"pkg.biligame.com", "pkg.biligame.com.evil.invalid"}, {"https://", "http://"}, {"pkg.biligame.com", "127.0.0.1"},
	} {
		body := strings.Replace(good, tc.from, tc.to, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		v, err := (OfficialSource{testOrigin: server.URL}).Discover(t.Context(), "apk")
		server.Close()
		if tc.from == "" {
			if err != nil || v.Version != "v220" {
				t.Fatal(v, err)
			}
		} else if err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}

func releaseJSON(tag, digest string) string {
	name := "MAA-" + tag + "-linux-" + linuxArch() + ".tar.gz"
	return fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":"other.tar.gz"},{"name":%q,"size":7,"browser_download_url":%q,"digest":%q}]}`,
		tag, name, "https://github.com/MaaAssistantArknights/MaaAssistantArknights/releases/download/"+tag+"/"+name, digest)
}

func TestOfficialMAADiscovery(t *testing.T) {
	ctx := t.Context()
	const tag = "v6.23.4"
	good := releaseJSON(tag, "")
	for _, body := range []string{good,
		strings.Replace(good, "https://github.com", "http://github.com", 1),
		strings.Replace(good, "github.com", "github.com.evil.invalid", 1),
		strings.Replace(good, "-linux-", "-windows-", 1),
		strings.Replace(good, `"size":7`, `"size":0`, 1),
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		source := OfficialSource{testOrigin: server.URL}
		v, err := source.Discover(ctx, "maa")
		if body == good {
			want := fmt.Sprintf("%x", sha256.Sum256([]byte("maa-official:"+tag+":"+linuxArch()+":"+v.URL)))
			if err != nil || v.SHA256 != want || v.Version != tag || v.Mode != officialCLI || v.Size != 7 {
				t.Fatal(v, err)
			}
			m, _, _ := fixture(t)
			m.Source = source
			m.SystemBinary = filepath.Join(t.TempDir(), "maa")
			if initial, err := m.Status(ctx); err != nil || initial.MAA.CurrentVersion != "system" {
				t.Fatal(initial, err)
			}
			// An explicit check must refresh even a recently cached fallback.
			if err := os.WriteFile(m.SystemBinary, []byte("#!/bin/sh\nset -eu\ntest \"$*\" = version\necho 'maa-cli v0.7.8'\necho 'MaaCore 6.23.4'\n"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := m.Check(ctx, "maa"); err != nil {
				t.Fatal(err)
			}
			s, err := m.Status(ctx)
			if err != nil || s.MAA.CurrentVersion != tag || s.MAA.Status != "active" || s.MAA.CanRollback {
				t.Fatal(s, err)
			}
			if err := m.Apply(ctx, "maa", true); err != nil {
				t.Fatal(err)
			}
			if id, err := m.current(); err != nil || id != "system" {
				t.Fatal(id, err)
			}
		} else if err == nil {
			t.Errorf("accepted %s", body)
		}
		server.Close()
	}
}

func officialStageFixture(t *testing.T) (*Manager, string, func(string), string) {
	t.Helper()
	m, _, _ := fixture(t)
	ctx := t.Context()
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("archive")))
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "http://release.test/repos/MaaAssistantArknights/MaaAssistantArknights/releases/latest" {
			t.Errorf("unexpected proxy request: %s", r.URL)
		}
		io.WriteString(w, releaseJSON("v6.24.0", digest))
	}))
	t.Cleanup(proxy.Close)
	m.Source = OfficialSource{Store: m.Store, testOrigin: "http://release.test"}
	if err := m.Store.SetSetting(ctx, "panel.settings", fmt.Sprintf(`{"updateProxyUrl":%q}`, proxy.URL)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	m.SystemBinary = filepath.Join(t.TempDir(), "system-maa")
	const cli = `#!/bin/sh
set -eu
case "$*" in
  version)
    echo 'maa-cli v0.7.8'
    if test "$MAA_DATA_DIR" = "@SYSTEM_DATA@"; then
      test -w "$PWD"
      echo 'MaaCore v6.23.4'
    else
      test -f "$MAA_DATA_DIR/lib/core"
      echo 'MaaCore v6.24.0'
    fi
    exit 0 ;;
  "--batch run "*)
    test "$6" = "--dry-run"
    test -s "$3"
    test -f "$MAA_DATA_DIR/lib/core"
    grep -q 'auto_update = false' "$MAA_CONFIG_DIR/cli.toml"
    grep -q 'http://127.0.0.1:' "$MAA_CONFIG_DIR/cli.toml"
    test -s "$MAA_CACHE_DIR/StageActivityV2.json"
    echo dry-run >> "$MAA_DATA_DIR/checks"
    exit 0 ;;
esac
test "$0" = "$PWD/bin/maa"
test "$HTTP_PROXY" = "@PROXY@"
test "$HTTPS_PROXY" = "$HTTP_PROXY"
test "$MAA_DATA_DIR" = "$PWD/data"
test "$MAA_CONFIG_DIR" = "$PWD/config"
test "$MAA_CACHE_DIR" = "$PWD/cache"
test "$MAA_STATE_DIR" = "$PWD/state"
test -d config && test -d state && test -d cache && test -d data
case "$*" in
  "--batch install stable --test-time 0")
    mkdir -p data/lib data/resource
    echo core > data/lib/core
    echo '{}' > data/resource/tasks.json
    printf 'archive' > cache/MAA-v6.24.0-linux-@ARCH@.tar.gz ;;
  "--batch hot-update")
    test -s data/lib/core
    echo '{}' > cache/StageActivityV2.json
    for lang in '' platform_diff/iOS/resource/ global/YoStarEN/resource/ global/YoStarJP/resource/ global/YoStarKR/resource/ global/txwy/resource/; do
      mkdir -p "cache/resource/${lang}tasks"
      echo '{}' > "cache/resource/${lang}tasks/tasks.json"
    done ;;
  *) exit 1 ;;
esac
`
	script := strings.NewReplacer("@SYSTEM_DATA@", filepath.Join(os.Getenv("XDG_DATA_HOME"), "maa"), "@PROXY@", proxy.URL, "@ARCH@", linuxArch()).Replace(cli)
	writeCLI := func(s string) {
		t.Helper()
		if err := os.WriteFile(m.SystemBinary, []byte(s), 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeCLI(script)
	if err := m.Check(ctx, "maa"); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status(ctx)
	if err != nil || status.MAA.CurrentVersion != "v6.23.4" || status.MAA.Status != "observing" || status.MAA.Candidate.IdentityHash != digest {
		t.Fatal(status, err)
	}
	return m, script, writeCLI, status.MAA.Candidate.ID
}

func TestStageChecksDetachedAndQueuedSnapshots(t *testing.T) {
	for _, kind := range []string{"single", "calendar", "queued"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			m, script, writeCLI, _ := officialStageFixture(t)
			writeCLI(strings.Replace(script, "echo dry-run", `if grep -q obsolete "$3"; then exit 1; fi
    echo dry-run`, 1))
			source, err := m.Tasks.CreateSingleTask(ctx, domain.SingleTask{Name: "旧版任务", Mode: domain.TaskModeSource, SourceContent: "[[tasks]]\ntype = 'obsolete'\n"})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "queued" {
				_, raw, _, err := m.Tasks.FreezeTask(source)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := m.Store.InsertRun(ctx, domain.Run{ID: "queued", Origin: domain.OriginManual, Status: domain.RunQueued, SnapshotJSON: raw}); err != nil {
					t.Fatal(err)
				}
			} else {
				block := domain.SequenceBlock{Kind: domain.SeqBlockSingle, RefID: source.ID, LocalTime: "12:00"}
				if kind == "calendar" {
					d := domain.DateScheduleInstance{ID: "future", Name: "日期排程", StartDate: "2099-01-01", EndDate: "2099-01-01", Entries: []domain.PlanEntry{{TaskID: source.ID, LocalTime: "12:00"}}}
					if err := m.Store.SaveDateScheduleInstance(ctx, &d); err != nil {
						t.Fatal(err)
					}
					block = domain.SequenceBlock{Kind: domain.SeqBlockDateSchedule, RefID: d.ID}
				}
				if _, err := m.Store.SaveActiveSequence(ctx, domain.ActiveSequence{Blocks: []domain.SequenceBlock{block}}, 0); err != nil {
					t.Fatal(err)
				}
			}
			if err := m.Store.DeleteOrArchiveSingleTask(ctx, source.ID, false); err != nil {
				t.Fatal(err)
			}
			if err := m.Apply(ctx, "maa", true); err == nil || !strings.Contains(err.Error(), "旧版任务 预检失败") {
				t.Fatalf("expected rejection of %s snapshot, got %v", kind, err)
			}
			if active, err := m.current(); err != nil || active != "system" {
				t.Fatal(active, err)
			}
		})
	}
}

func TestOfficialMAAStageAndRollback(t *testing.T) {
	ctx := t.Context()
	m, script, writeCLI, id := officialStageFixture(t)
	// A queued copy of a template should not add a second dry-run.
	original, err := m.Store.GetSingleTask(ctx, "task-bili-daily")
	if err != nil {
		t.Fatal(err)
	}
	_, raw, _, err := m.Tasks.FreezeTask(original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Store.InsertRun(ctx, domain.Run{ID: "duplicate", Origin: domain.OriginManual, Status: domain.RunQueued, SnapshotJSON: raw}); err != nil {
		t.Fatal(err)
	}
	staged := filepath.Join(m.root(), "staging", id)
	for _, tc := range []struct{ before, after, problem string }{
		{"printf 'archive' > cache/", "printf 'archive' > cache/other-", "SHA-256"},
		{"printf 'archive'", "printf 'corrupt'", "SHA-256"},
		{"MaaCore v6.24.0", "MaaCore v6.25.0", "版本不匹配"},
		{"echo 'MaaCore v6.24.0'", "exit 1", "执行 maa version 失败"},
		{"MaaCore v6.24.0", "unknown", "未输出可识别"},
		{"global/txwy/resource/", "", "txwy"},
		{"echo dry-run", "exit 1; echo dry-run", "预检失败"},
	} {
		writeCLI(strings.Replace(script, tc.before, tc.after, 1))
		if err := m.Apply(ctx, "maa", true); err == nil || !strings.Contains(err.Error(), tc.problem) {
			t.Fatalf("expected %s, got %v", tc.problem, err)
		}
		if _, err := os.Stat(staged); !os.IsNotExist(err) {
			t.Fatal("failed stage not removed", err)
		}
		if active, err := m.current(); err != nil || active != "system" {
			t.Fatal(active, err)
		}
	}
	writeCLI(script)
	slot := &testSlot{busy: true}
	m.Coordinator = slot
	if err := m.Apply(ctx, "maa", true); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	if !validBundle(staged) {
		t.Fatal("invalid staged bundle")
	}
	if active, err := m.current(); err != nil || active != "system" {
		t.Fatal(active, err)
	}
	tasks, err := m.Store.ListSingleTasks(ctx, false)
	if err != nil || len(tasks) == 0 {
		t.Fatal(tasks, err)
	}
	checks, err := os.ReadFile(filepath.Join(staged, "data/checks"))
	if err != nil || strings.Count(string(checks), "dry-run") != len(tasks) {
		t.Fatal(string(checks), err)
	}
	for _, name := range []string{"config", "state", "cache/MAA-v6.24.0-linux-" + linuxArch() + ".tar.gz"} {
		if _, err := os.Stat(filepath.Join(staged, name)); !os.IsNotExist(err) {
			t.Fatal("stale installer files", name, err)
		}
	}
	slot.busy = false
	if err := m.Apply(ctx, "maa", true); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(m.root(), "current")
	if target, err := os.Readlink(link); err != nil || target != "releases/"+id {
		t.Fatal(target, err)
	}
	manifest, err := os.ReadFile(filepath.Join(link, "manifest.json"))
	if err != nil || string(manifest) != `{"source":"official_cli","version":"v6.24.0"}` {
		t.Fatal(string(manifest), err)
	}
	status, err := m.Status(ctx)
	if err != nil || status.MAA.CurrentVersion != "v6.24.0" || status.MAA.PreviousVersion != "v6.23.4" || !status.MAA.CanRollback {
		t.Fatal(status, err)
	}
	if err := m.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Check(ctx, "maa"); err != nil {
		t.Fatal(err)
	}
	status, err = m.Status(ctx)
	if err != nil || status.MAA.Status != "rolled_back" || status.MAA.CurrentVersion != "v6.23.4" || status.MAA.CanRollback {
		t.Fatal(status, err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("current link still exists", err)
	}
}

type capturePublisher struct {
	mu     chan struct{}
	events []UpdateStatusSnapshot
}

func (p *capturePublisher) Publish(eventType string, payload any) {
	if eventType != "update.status_changed" {
		return
	}
	snap, ok := payload.(UpdateStatusSnapshot)
	if !ok {
		return
	}
	p.mu <- struct{}{}
	p.events = append(p.events, snap)
	<-p.mu
}

func TestDownloadAndOfficialCacheProgress(t *testing.T) {
	ctx := t.Context()
	m, _, _ := fixture(t)
	pub := &capturePublisher{mu: make(chan struct{}, 1)}
	m.Publisher = pub

	// 1. Go streaming download emits progress snapshots and clears after apply completes.
	if err := m.Check(ctx, "apk"); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(ctx, "apk", true); err != nil {
		t.Fatal(err)
	}
	pub.mu <- struct{}{}
	events := append([]UpdateStatusSnapshot(nil), pub.events...)
	<-pub.mu
	var sawDownloading bool
	for _, ev := range events {
		if ev.APK.Progress != nil && ev.APK.Progress.Phase == "downloading" && ev.APK.Progress.TotalBytes > 0 {
			sawDownloading = true
			if ev.APK.Progress.Percent < 0 || ev.APK.Progress.Percent > 100 {
				t.Fatalf("invalid percent: %+v", ev.APK.Progress)
			}
		}
	}
	if !sawDownloading {
		t.Fatalf("expected downloading progress event for APK, saw %d events", len(events))
	}
	if st, err := m.Status(ctx); err != nil || st.APK.Progress != nil {
		t.Fatalf("expected progress cleared after apply, got %+v err=%v", st.APK.Progress, err)
	}

	// 2. Official CLI cache watcher ignores manifest metadata, tracks .partial size, and transitions to extracting.
	cacheDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cacheDir, "core-manifest-stable.json"), make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	if sz, complete := measureOfficialCacheDownload(cacheDir, "v6.23.5"); sz != 0 || complete {
		t.Fatalf("expected 0/false with only manifest file, got %d/%v", sz, complete)
	}
	base := "MAA-v6.23.5-linux-" + linuxArch() + ".tar.gz"
	partial := filepath.Join(cacheDir, base+".partial")
	if err := os.WriteFile(partial, make([]byte, 500), 0600); err != nil {
		t.Fatal(err)
	}
	if sz, complete := measureOfficialCacheDownload(cacheDir, "v6.23.5"); sz != 500 || complete {
		t.Fatalf("expected 500/false for partial, got %d/%v", sz, complete)
	}

	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.watchOfficialCacheProgress(watchCtx, cacheDir, "v6.23.5", 1000, 15*time.Millisecond, 0, nil)
	}()

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if p := m.getProgress("maa"); p != nil && p.DownloadedBytes == 500 && p.Percent == 50 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p := m.getProgress("maa"); p == nil || p.DownloadedBytes != 500 || p.Phase != "downloading" {
		cancel()
		<-done
		t.Fatalf("expected 500B downloading progress, got %+v", p)
	}

	if err := os.Rename(partial, filepath.Join(cacheDir, base)); err != nil {
		cancel()
		<-done
		t.Fatal(err)
	}
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if p := m.getProgress("maa"); p != nil && p.Phase == "extracting" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if p := m.getProgress("maa"); p == nil || p.Phase != "extracting" || p.Percent != 100 {
		cancel()
		<-done
		t.Fatalf("expected extracting phase at 100%%, got %+v", p)
	}
	cancel()
	<-done
}

func TestOfficialMAADiscoveryPrefersMAAAPIAndFallsBackToGitHub(t *testing.T) {
	ctx := t.Context()
	const tag = "v6.23.5"
	maaHits, ghHits := 0, 0
	failMAA := false

	maaServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		maaHits++
		if r.URL.Path != officialMAAManifestPath {
			http.NotFound(w, r)
			return
		}
		if failMAA {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		fmt.Fprintf(w, `{"version":%q,"details":%s}`, tag, releaseJSON(tag, ""))
	}))
	defer maaServer.Close()

	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ghHits++
		if r.URL.Path != officialGitHubReleasePath {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, releaseJSON("v6.23.6", ""))
	}))
	defer ghServer.Close()

	src := OfficialSource{testMAAOrigin: maaServer.URL, testOrigin: ghServer.URL}

	// 1. Primary api.maa.plus succeeds without calling GitHub.
	v, err := src.Discover(ctx, "maa")
	if err != nil || v.Version != tag || maaHits != 1 || ghHits != 0 {
		t.Fatalf("expected api.maa.plus primary hit, got v=%+v err=%v maaHits=%d ghHits=%d", v, err, maaHits, ghHits)
	}

	if err := verifyCLIArchive(t.TempDir(), v); err != nil {
		t.Fatalf("digest-less api.maa.plus release without retained archive: %v", err)
	}

	// 2. When api.maa.plus fails, seamlessly falls back to GitHub Releases API.
	failMAA = true
	v, err = src.Discover(ctx, "maa")
	if err != nil || v.Version != "v6.23.6" || maaHits != 2 || ghHits != 1 {
		t.Fatalf("expected GitHub fallback, got v=%+v err=%v maaHits=%d ghHits=%d", v, err, maaHits, ghHits)
	}
}

func TestOfficialDownloadStallTimeoutAndPartialResumeAcrossReconcile(t *testing.T) {
	ctx := t.Context()
	m, _, _ := fixture(t)
	const version = "v6.23.5"
	full, partial := officialArchiveNames(version)

	// Record a pending MAA candidate and simulate an interrupted staging partial before Reconcile.
	c := store.UpdateCandidate{
		ID:           "upd-resume-test",
		Kind:         "maa",
		Version:      version,
		IdentityHash: "sha256:resume",
		Manifest:     `{"version":"v6.23.5"}`,
		Status:       "downloading",
		UpdatedAt:    time.Now().UnixMilli(),
	}
	if err := m.Store.SaveUpdate(ctx, c); err != nil {
		t.Fatal(err)
	}
	oldCache := filepath.Join(m.root(), "staging", c.ID, "cache")
	if err := os.MkdirAll(oldCache, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldCache, partial), make([]byte, 600), 0600); err != nil {
		t.Fatal(err)
	}

	// Reconcile rescues the .partial into download-cache even though staging/ is wiped.
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.downloadCacheDir(), partial)); err != nil {
		t.Fatalf("expected rescued partial in download-cache, got %v", err)
	}

	// Restoring into a fresh staging cache preserves the 600B partial and initializes progress at 60%.
	nextCache := t.TempDir()
	m.restoreOfficialDownloadCache(nextCache, version)
	if info, err := os.Stat(filepath.Join(nextCache, partial)); err != nil || info.Size() != 600 {
		t.Fatalf("expected restored 600B partial, got info=%v err=%v", info, err)
	}

	// Stall watcher fires onStall when no growth happens within stallTimeout.
	stalled := make(chan struct{}, 1)
	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.watchOfficialCacheProgress(watchCtx, nextCache, version, 1000, 15*time.Millisecond, 60*time.Millisecond, func() {
			select {
			case stalled <- struct{}{}:
			default:
			}
			cancel()
		})
	}()
	select {
	case <-stalled:
	case <-time.After(time.Second):
		cancel()
		t.Fatal("expected stall callback to fire")
	}
	<-done
	if p := m.getProgress("maa"); p == nil || p.DownloadedBytes != 600 || p.Percent != 60 {
		t.Fatalf("expected resumed initial progress 60%% (600B), got %+v", p)
	}

	// Saving back preserves the partial; once candidate becomes active, Reconcile clears download-cache.
	m.saveOfficialDownloadCache(nextCache, version)
	if _, err := os.Stat(filepath.Join(m.downloadCacheDir(), partial)); err != nil {
		t.Fatalf("expected saved partial in download-cache, got %v", err)
	}
	_ = full
	c.Status = "active"
	if err := m.Store.SaveUpdate(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := m.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.downloadCacheDir()); !os.IsNotExist(err) {
		t.Fatalf("expected download-cache removed once active, err=%v", err)
	}
}

func TestDismissUpdateHistory(t *testing.T) {
	ctx := t.Context()
	m, _, _ := fixture(t)
	now := time.Now().UnixMilli()
	failed := store.UpdateCandidate{
		ID:           "upd-failed-1",
		Kind:         "maa",
		Version:      "v6.23.5",
		IdentityHash: "sha256:fail1",
		Manifest:     `{"version":"v6.23.5"}`,
		Status:       "failed",
		Error:        "network timeout",
		UpdatedAt:    now,
	}
	active := store.UpdateCandidate{
		ID:           "upd-active-1",
		Kind:         "apk",
		Version:      "2.8.01",
		IdentityHash: "md5:ok1",
		Manifest:     `{"version":"2.8.01"}`,
		Status:       "active",
		UpdatedAt:    now + 1000,
	}
	if err := m.Store.SaveUpdate(ctx, failed); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.SaveUpdate(ctx, active); err != nil {
		t.Fatal(err)
	}
	if err := m.DismissHistory(ctx, failed.ID); err != nil {
		t.Fatal(err)
	}
	st, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 1 || st.History[0].ID != active.ID {
		t.Fatalf("expected only active item remaining, got %+v", st.History)
	}
	// If the same candidate later transitions with a newer UpdatedAt, it becomes visible again.
	failed.Status = "active"
	failed.Error = ""
	failed.UpdatedAt = now + 5000
	if err := m.Store.SaveUpdate(ctx, failed); err != nil {
		t.Fatal(err)
	}
	st, err = m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.History) != 2 {
		t.Fatalf("expected re-updated candidate to reappear in history, got %+v", st.History)
	}
}

func TestOfficialAPKSignaturePolicy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	official := androidVerifier(OfficialSource{}, "")
	if official.Ready() == nil {
		t.Fatal("missing tools accepted")
	}
	tool := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	line := "echo 'Signer #1 certificate SHA-256 digest: " + strings.Repeat("a", 64) + "'"
	tool("apksigner", line)
	tool("aapt", "echo \"package: name='"+PackageName+"' versionCode='2'\"")
	path := filepath.Join(dir, "test.apk")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for _, name := range []string{"AndroidManifest.xml", "lib/arm64-v8a/test.so"} {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = official.Verify(t.Context(), path); err != nil {
		t.Fatal(err)
	}
	t.Run("local upload without pin works offline via native verification", func(t *testing.T) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		m, _, _ := fixture(t)
		m.Coordinator = &testSlot{busy: true}
		m.Verifier = official
		m.Source = OfficialSource{testOrigin: "http://127.0.0.1:1"}
		upload := func(data []byte) error {
			return m.UploadAPK(t.Context(), "game.apk", int64(len(data)), bytes.NewReader(data))
		}
		if err := upload(data); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("expected offline verified file to reach update lease, got %v", err)
		}
		m.Verifier = androidVerifier(HTTPSource{}, "")
		if err := upload(data); err == nil || !strings.Contains(err.Error(), "MAA_EZGUI_APK_CERT_SHA256") {
			t.Fatal(err)
		}
		if files, err := os.ReadDir(filepath.Join(m.DataDir, "apk-staging")); err != nil || len(files) != 0 {
			t.Fatal(files, err)
		}
	})
	for _, v := range []AndroidVerifier{
		androidVerifier(OfficialSource{HTTPSource: HTTPSource{APKURL: "https://example.org"}}, ""),
		androidVerifier(OfficialSource{}, ":"),
		androidVerifier(OfficialSource{}, strings.Repeat("b", 64)),
	} {
		if _, err = v.Verify(t.Context(), path); err == nil {
			t.Fatal("unsafe signer accepted")
		}
	}
	for _, body := range []string{"exit 1", line + "\n" + line, "exit 0"} {
		tool("apksigner", body)
		if _, err = official.Verify(t.Context(), path); err == nil {
			t.Fatal("invalid signature accepted")
		}
	}
}

func TestFreshAPKDevice(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	for _, tc := range []struct {
		body   string
		absent bool
	}{
		{"echo package:android", true}, {"echo package:android; echo package:" + PackageName, false}, {"exit 1", false}, {"echo error", false},
	} {
		if err := os.WriteFile(filepath.Join(dir, "adb"), []byte("#!/bin/sh\nif [ \"$4\" = dumpsys ]; then exit 1; fi\n"+tc.body+"\n"), 0755); err != nil {
			t.Fatal(err)
		}
		code, _, err := (ADBInstaller{}).Installed(t.Context())
		if (err == nil) != tc.absent || code != 0 {
			t.Fatal(tc, code, err)
		}
	}
}

func TestAPKFirstInstallRequiresManualApply(t *testing.T) {
	m, _, now := fixture(t)
	ctx := t.Context()
	for _, code := range []string{"2", "0"} {
		if err := m.Store.SetSetting(ctx, "sim.installed", code); err != nil {
			t.Fatal(err)
		}
		if err := m.Check(ctx, "apk"); err != nil {
			t.Fatal(err)
		}
	}
	*now = now.Add(2 * time.Hour)
	if err := m.Apply(ctx, "apk", false); err != nil {
		t.Fatal(err)
	}
	if n, _, err := m.Installer.Installed(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if err := m.Apply(ctx, "apk", true); err != nil {
		t.Fatal(err)
	}
	if n, _, err := m.Installer.Installed(ctx); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}

type apkTestSource struct {
	*SimUpdateSource
	discoverErr, openErr error
	opens                int
	useMD5               bool
}

func (s *apkTestSource) Discover(ctx context.Context, kind string) (Manifest, error) {
	if s.discoverErr != nil {
		return Manifest{}, s.discoverErr
	}
	v, err := s.SimUpdateSource.Discover(ctx, kind)
	v.URL += "?token=private"
	if s.useMD5 {
		v.SHA256 = ""
		v.MD5 = fmt.Sprintf("%x", md5.Sum(s.payload(kind)))
	}
	return v, err
}
func (s *apkTestSource) Open(ctx context.Context, kind string, v Manifest) (io.ReadCloser, error) {
	s.opens++
	if s.openErr != nil {
		return nil, s.openErr
	}
	return s.SimUpdateSource.Open(ctx, kind, v)
}

func TestAPKErrorStageAndURLRedaction(t *testing.T) {
	for _, stage := range []string{"清单查询", "APK 文件下载"} {
		t.Run(stage, func(t *testing.T) {
			m, src, _ := fixture(t)
			s := &apkTestSource{SimUpdateSource: src}
			m.Source = s
			if stage == "清单查询" {
				s.discoverErr = &url.Error{Op: "Get", URL: "https://example.org/manifest?token=private", Err: io.ErrUnexpectedEOF}
			} else {
				s.openErr = errors.New("failed https://example.org/file.apk?token=private")
			}
			err := m.Apply(t.Context(), "apk", true)
			if err == nil || !strings.Contains(err.Error(), stage) || strings.Contains(err.Error(), "private") {
				t.Fatal(err)
			}
			snap, err := m.Status(t.Context())
			raw, _ := json.Marshal(snap)
			if err != nil || strings.Contains(string(raw), "private") || !strings.Contains(snap.APK.LastError, stage) {
				t.Fatal(snap.APK, err)
			}
		})
	}
}

type countingVerifier struct {
	APKVerifier
	calls  int
	reject bool
}

func (v *countingVerifier) Verify(ctx context.Context, path string) (APKInfo, error) {
	v.calls++
	if v.reject {
		return APKInfo{}, errors.New("APK 验签失败")
	}
	return v.APKVerifier.Verify(ctx, path)
}

func TestVerifiedAPKCacheAfterBootFailure(t *testing.T) {
	for _, scenario := range []string{"retry", "md5", "corrupt", "truncated", "expired", "newer", "rejected"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			m, src, now := fixture(t)
			source := &apkTestSource{SimUpdateSource: src, useMD5: scenario == "md5"}
			verifier := &countingVerifier{APKVerifier: m.Verifier}
			m.Source, m.Verifier = source, verifier
			code := 129
			m.Device = device.NewSimAdapter(device.SimConfig{BootExitCode: &code})
			if err := m.Apply(ctx, "apk", true); !errors.Is(err, domain.ErrBootExited) {
				t.Fatal(err)
			}
			if err := m.Reconcile(ctx); err != nil {
				t.Fatal(err)
			}
			files, err := os.ReadDir(m.apkCacheDir())
			if err != nil || len(files) != 1 || !strings.HasSuffix(files[0].Name(), ".apk") || verifier.calls != 1 || source.opens != 1 {
				t.Fatal(files, err, verifier.calls, source.opens)
			}
			path := filepath.Join(m.apkCacheDir(), files[0].Name())
			wantOpens := 1
			switch scenario {
			case "corrupt", "truncated":
				data := src.payload("apk")
				if scenario == "truncated" {
					data = data[:5]
				} else {
					data[0] ^= 1
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				*now = now.Add(time.Minute)
				wantOpens++
			case "expired", "newer":
				if scenario == "expired" {
					*now = now.Add(24 * time.Hour)
					if err := m.Reconcile(ctx); err != nil {
						t.Fatal(err)
					}
				} else {
					src.VersionCode = 3
					*now = now.Add(time.Minute)
					if err := m.Check(ctx, "apk"); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("obsolete cache retained: %v", err)
				}
				wantOpens++
			case "rejected":
				verifier.reject = true
			}
			m.Device = device.NewSimAdapter(device.SimConfig{})
			err = m.Apply(ctx, "apk", true)
			if scenario == "rejected" {
				if err == nil || !strings.Contains(err.Error(), "验签失败") {
					t.Fatal(err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			files, err = os.ReadDir(m.apkCacheDir())
			if err != nil || len(files) != 0 || source.opens != wantOpens || verifier.calls != 2 {
				t.Fatalf("files=%v err=%v downloads=%d verifications=%d", files, err, source.opens, verifier.calls)
			}
		})
	}
}
