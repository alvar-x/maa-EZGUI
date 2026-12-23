package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/prts"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

const (
	officialCLI                 = "official_cli"
	officialMAAManifestOrigin   = "https://api.maa.plus"
	officialMAAManifestPath     = "/MaaAssistantArknights/api/version/stable.json"
	officialGitHubOrigin        = "https://api.github.com"
	officialGitHubReleasePath   = "/repos/MaaAssistantArknights/MaaAssistantArknights/releases/latest"
	officialInstallMaxDuration  = 4 * time.Hour
	officialInstallStallTimeout = 10 * time.Minute
	officialHotUpdateTimeout    = 15 * time.Minute
)

// OfficialSource uses the upstream API only for tracks without a custom
// manifest. HTTPSource itself remains opt-in and never guesses an endpoint.
type OfficialSource struct {
	PanelVersion string
	HTTPSource
	Store         *store.Store
	testOrigin    string // package-local httptest origin (APK & GitHub fallback), never read from settings
	testMAAOrigin string // package-local httptest origin for api.maa.plus, never read from settings
}

func (s OfficialSource) Discover(ctx context.Context, kind string) (Manifest, error) {
	if s.endpoint(kind) != "" {
		return s.HTTPSource.Discover(ctx, kind)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	switch kind {
	case "apk":
		return s.discoverAPK(ctx)
	case "maa":
		return s.discoverMAA(ctx)
	default:
		return Manifest{}, errors.New("invalid update kind")
	}
}

func (s OfficialSource) Open(ctx context.Context, kind string, v Manifest) (io.ReadCloser, error) {
	if kind == "apk" && s.APKURL == "" {
		return fetchAPK(ctx, v.URL, s.testOrigin, s.PanelVersion, allowedAPK)
	}
	return s.HTTPSource.Open(ctx, kind, v)
}

func updateProxy(ctx context.Context, st *store.Store) (*url.URL, error) {
	if st == nil {
		return nil, nil
	}
	raw, err := st.GetSetting(ctx, "panel.settings")
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings struct {
		Proxy string `json:"updateProxyUrl"`
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return nil, err
	}
	if settings.Proxy == "" {
		return nil, nil
	}
	return prts.ParseProxyURL(settings.Proxy)
}

type officialReleasePayload struct {
	Tag    string `json:"tag_name"`
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func parseOfficialRelease(release officialReleasePayload) (Manifest, error) {
	arch := linuxArch()
	if arch == "" || !filepath.IsLocal(release.Tag) || filepath.Base(release.Tag) != release.Tag || release.Tag == "." {
		return Manifest{}, errors.New("无效的 MAA 平台或版本")
	}
	for _, a := range release.Assets {
		if a.Name != "MAA-"+release.Tag+"-linux-"+arch+".tar.gz" {
			continue
		}
		u, err := url.Parse(a.URL)
		if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil || a.Size <= 0 || a.Size > 8<<30 {
			return Manifest{}, errors.New("无效的 MAA 发布文件")
		}
		digest, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || !validHex(digest, sha256.Size) {
			// This fallback identifies a release only. The CLI owns the download.
			digest = officialIdentity(release.Tag, arch, a.URL)
		}
		return Manifest{Version: release.Tag, URL: a.URL, SHA256: strings.ToLower(digest), Size: a.Size, Mode: officialCLI}, nil
	}
	return Manifest{}, errors.New("未找到匹配的 Linux MAA 发布文件")
}

// officialHost returns an empty host for anything outside HTTPS on port 443.
func officialHost(u *url.URL) string {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" && u.Port() != "443" {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

func maaMetadataRedirect(req *http.Request, via []*http.Request) error {
	if len(via) <= 4 {
		switch officialHost(req.URL) {
		case "api.maa.plus", "api.github.com", "github.com":
			return nil
		}
	}
	return http.ErrUseLastResponse
}

func (s OfficialSource) officialHTTPClient(proxy *url.URL, allowLocal bool) http.Client {
	tr := &http.Transport{DisableKeepAlives: true}
	if proxy != nil {
		tr.Proxy = http.ProxyURL(proxy)
	} else if !allowLocal {
		tr.DialContext = publicDialer().DialContext
	}
	return http.Client{Transport: tr, CheckRedirect: maaMetadataRedirect}
}

func (s OfficialSource) fetchMAAOfficialAPI(ctx context.Context, client http.Client, origin string) (Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+officialMAAManifestPath, nil)
	if err != nil {
		return Manifest{}, err
	}
	req.Header.Set("User-Agent", "maa-EZGUI/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return Manifest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Manifest{}, fmt.Errorf("MAA 官方接口 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Version string                 `json:"version"`
		Details officialReleasePayload `json:"details"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return Manifest{}, err
	}
	if payload.Details.Tag == "" {
		payload.Details.Tag = payload.Version
	}
	return parseOfficialRelease(payload.Details)
}

func (s OfficialSource) fetchMAAGitHubAPI(ctx context.Context, client http.Client, origin string) (Manifest, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+officialGitHubReleasePath, nil)
	if err != nil {
		return Manifest{}, err
	}
	req.Header.Set("User-Agent", "maa-EZGUI/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return Manifest{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Manifest{}, fmt.Errorf("GitHub Releases HTTP %d", resp.StatusCode)
	}
	var release officialReleasePayload
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&release); err != nil {
		return Manifest{}, err
	}
	return parseOfficialRelease(release)
}

func (s OfficialSource) discoverMAA(ctx context.Context) (Manifest, error) {
	proxy, err := updateProxy(ctx, s.Store)
	if err != nil {
		return Manifest{}, err
	}
	allowLocal := s.testOrigin != "" || s.testMAAOrigin != ""
	client := s.officialHTTPClient(proxy, allowLocal)

	// Production: prefer api.maa.plus (direct domestic CDN, no GitHub API rate limit),
	// falling back seamlessly to GitHub Releases API if api.maa.plus is unavailable.
	// Tests that only set testOrigin keep targeting the GitHub release fixture directly.
	if s.testMAAOrigin != "" || s.testOrigin == "" {
		maaOrigin := officialMAAManifestOrigin
		if s.testMAAOrigin != "" {
			maaOrigin = s.testMAAOrigin
		}
		maaCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		v, maaErr := s.fetchMAAOfficialAPI(maaCtx, client, maaOrigin)
		cancel()
		if maaErr == nil {
			return v, nil
		}
		if s.testMAAOrigin != "" && s.testOrigin == "" {
			return Manifest{}, maaErr
		}
	}

	ghOrigin := officialGitHubOrigin
	if s.testOrigin != "" {
		ghOrigin = s.testOrigin
	}
	return s.fetchMAAGitHubAPI(ctx, client, ghOrigin)
}

func officialIdentity(tag, arch, link string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("maa-official:"+tag+":"+arch+":"+link)))
}

func linuxArch() string {
	return map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
}

var coreVersionLine = regexp.MustCompile(`(?im)^\s*MaaCore\s*:?\s*(v?[0-9]+(?:\.[0-9]+)+(?:[-+][0-9A-Za-z.-]+)?)\s*$`)

func cliEnv(dir, data string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "LANG=C.UTF-8", "TZ=Asia/Shanghai",
		"MAA_DATA_DIR=" + data, "MAA_CONFIG_DIR=" + filepath.Join(dir, "config"),
		"MAA_CACHE_DIR=" + filepath.Join(dir, "cache"), "MAA_STATE_DIR=" + filepath.Join(dir, "state")}
}

func coreVersion(ctx context.Context, binary, dir string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "version")
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", fmt.Errorf("读取 MaaCore 版本超时或取消: %w", ctx.Err())
	}
	if err != nil {
		return "", errors.New("执行 maa version 失败，请检查 maa-cli 和 MaaCore 运行库（含 libatomic1）")
	}
	if match := coreVersionLine.FindSubmatch(out); match != nil {
		return "v" + strings.TrimLeft(string(match[1]), "vV"), nil
	}
	return "", errors.New("maa version 未输出可识别的 MaaCore 版本")
}

func sameCoreVersion(a, b string) bool {
	return strings.TrimPrefix(a, "v") == strings.TrimPrefix(b, "v")
}

func (m *Manager) systemCoreVersion(ctx context.Context, refresh bool) string {
	if _, sim := m.Source.(*SimUpdateSource); sim {
		return "system"
	}
	// Status is also emitted at each transition. Avoid launching a subprocess
	// for every subscriber poll or progress event.
	m.versionMu.Lock()
	defer m.versionMu.Unlock()
	if !refresh && time.Since(m.versionChecked) < time.Minute {
		return m.systemVersion
	}
	dir, err := os.MkdirTemp("", "maa-version-*")
	if err != nil {
		return "system"
	}
	defer os.RemoveAll(dir)
	version, err := coreVersion(ctx, m.SystemBinary, dir, cliEnv(dir, maa.DefaultDataDir()))
	if err != nil {
		version = "system"
	}
	if ctx.Err() == nil {
		m.versionChecked, m.systemVersion = time.Now(), version
	}
	return version
}

func copyCLI(binary, target string) error {
	path, err := exec.LookPath(binary)
	if err != nil {
		return err
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

func (m *Manager) stageOfficial(ctx context.Context, dir string, v Manifest) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for _, sub := range []string{"bin", "data", "cache", "config", "state"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			return err
		}
	}
	binary := filepath.Join(dir, "bin/maa")
	if err := copyCLI(m.SystemBinary, binary); err != nil {
		return err
	}
	proxy, err := updateProxy(ctx, m.Store)
	if err != nil {
		return err
	}
	env := cliEnv(dir, filepath.Join(dir, "data"))
	if proxy != nil {
		p := proxy.String()
		env = append(env, "HTTP_PROXY="+p, "HTTPS_PROXY="+p, "http_proxy="+p, "https_proxy="+p)
	}
	cacheDir := filepath.Join(dir, "cache")
	m.restoreOfficialDownloadCache(cacheDir, v.Version)

	runWithCtx := func(runCtx context.Context, args ...string) error {
		cmd := exec.CommandContext(runCtx, binary, append([]string{"--batch"}, args...)...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, 3*time.Second
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("maa %s: %w", args[0], errors.Join(err, runCtx.Err()))
		}
		return nil
	}

	installCtx, cancelInstall := context.WithTimeout(ctx, officialInstallMaxDuration)
	defer cancelInstall()
	var stalled atomic.Bool
	stallLimit := m.stallTimeout
	if stallLimit <= 0 {
		stallLimit = officialInstallStallTimeout
	}

	watchCtx, stopWatch := context.WithCancel(installCtx)
	var watchWG sync.WaitGroup
	watchWG.Add(1)
	go func() {
		defer watchWG.Done()
		m.watchOfficialCacheProgress(watchCtx, cacheDir, v.Version, v.Size, 500*time.Millisecond, stallLimit, func() {
			stalled.Store(true)
			cancelInstall()
		})
	}()
	installErr := runWithCtx(installCtx, "install", "stable", "--test-time", "0")
	stopWatch()
	watchWG.Wait()
	if installErr != nil {
		m.saveOfficialDownloadCache(cacheDir, v.Version)
		if stalled.Load() {
			return errors.New("MAA 下载长时间无进度（已保留断点，下次重试将自动续传）")
		}
		return installErr
	}
	p := calcProgress("verifying", v.Size, v.Size, 0)
	m.setProgress(ctx, "maa", &p)
	if err := verifyCLIArchive(dir, v); err != nil {
		m.clearOfficialDownloadCache()
		return err
	}
	m.clearOfficialDownloadCache()
	// Stable can change during the observation window or lag behind GitHub.
	version, err := coreVersion(ctx, binary, dir, env)
	if err != nil {
		return err
	}
	if !sameCoreVersion(version, v.Version) {
		return fmt.Errorf("MaaCore 版本不匹配: %q (预期 %s)", version, v.Version)
	}
	hotCtx, cancelHot := context.WithTimeout(ctx, officialHotUpdateTimeout)
	defer cancelHot()
	if err := runWithCtx(hotCtx, "hot-update"); err != nil {
		return err
	}
	for _, sub := range []string{"config", "state"} {
		if err := os.RemoveAll(filepath.Join(dir, sub)); err != nil {
			return err
		}
	}
	manifest, err := json.Marshal(map[string]string{"version": v.Version, "source": officialCLI})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0600)
}

// A published content digest requires the installer archive. Digest-less
// releases use a synthetic identity and may have no retained archive.
func verifyCLIArchive(dir string, v Manifest) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	arch := linuxArch()
	name := "cache/MAA-" + v.Version + "-linux-" + arch + ".tar.gz"
	hasDigest := v.SHA256 != officialIdentity(v.Version, arch, v.URL)
	file, err := root.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		if hasDigest {
			return fmt.Errorf("MAA 发布文件缺失，无法校验 SHA-256: %w", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != v.Size {
		return errors.New("MAA 发布文件大小不匹配")
	}
	if hasDigest {
		hash := sha256.New()
		if _, err := io.Copy(hash, file); err != nil {
			return err
		}
		if fmt.Sprintf("%x", hash.Sum(nil)) != v.SHA256 {
			return errors.New("MAA 发布文件 SHA-256 不匹配")
		}
	}
	return root.Remove(name)
}

func measureOfficialCacheDownload(cacheDir, version string) (int64, bool) {
	arch := linuxArch()
	base := "MAA-" + version + "-linux-" + arch + ".tar.gz"
	if info, err := os.Stat(filepath.Join(cacheDir, base)); err == nil && info.Mode().IsRegular() {
		return info.Size(), true
	}
	if info, err := os.Stat(filepath.Join(cacheDir, base+".partial")); err == nil && info.Mode().IsRegular() {
		return info.Size(), false
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return 0, false
	}
	var best int64
	complete := false
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		isPartial := strings.HasSuffix(name, ".tar.gz.partial") || strings.HasSuffix(name, ".zip.partial")
		isArchive := strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".zip")
		if !isPartial && !isArchive {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if info.Size() >= best {
			best = info.Size()
			complete = isArchive
		}
	}
	return best, complete
}

func (m *Manager) downloadCacheDir() string {
	return filepath.Join(m.root(), "download-cache")
}

func officialArchiveNames(version string) (string, string) {
	arch := linuxArch()
	if arch == "" || !filepath.IsLocal(version) || filepath.Base(version) != version || version == "." {
		return "", ""
	}
	full := "MAA-" + version + "-linux-" + arch + ".tar.gz"
	return full, full + ".partial"
}

func (m *Manager) restoreOfficialDownloadCache(cacheDir, version string) {
	full, partial := officialArchiveNames(version)
	if full == "" {
		return
	}
	storeDir := m.downloadCacheDir()
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		path := filepath.Join(storeDir, name)
		if name != full && name != partial {
			_ = os.RemoveAll(path)
			continue
		}
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
			_ = os.RemoveAll(path)
			continue
		}
		_ = os.Rename(path, filepath.Join(cacheDir, name))
	}
}

func (m *Manager) saveOfficialDownloadCache(cacheDir, version string) {
	full, partial := officialArchiveNames(version)
	if full == "" {
		return
	}
	storeDir := m.downloadCacheDir()
	if err := os.MkdirAll(storeDir, 0700); err != nil {
		return
	}
	for _, name := range []string{partial, full} {
		src := filepath.Join(cacheDir, name)
		info, err := os.Lstat(src)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() == 0 {
			continue
		}
		dst := filepath.Join(storeDir, name)
		if existing, err := os.Lstat(dst); err == nil && existing.Mode().IsRegular() && existing.Size() > info.Size() {
			continue
		}
		_ = os.Remove(dst)
		_ = os.Rename(src, dst)
	}
}

func (m *Manager) clearOfficialDownloadCache() {
	_ = os.RemoveAll(m.downloadCacheDir())
}

func (m *Manager) rescueStagingDownloadCache(ctx context.Context) {
	c, err := m.Store.LatestUpdate(ctx, "maa")
	if err != nil || c.Status == "active" || c.Version == "" {
		m.clearOfficialDownloadCache()
		return
	}
	stagingRoot := filepath.Join(m.root(), "staging")
	entries, err := os.ReadDir(stagingRoot)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			m.saveOfficialDownloadCache(filepath.Join(stagingRoot, entry.Name(), "cache"), c.Version)
		}
	}
	// Prune any cached partials from older versions that no longer match the active candidate.
	full, partial := officialArchiveNames(c.Version)
	if full == "" {
		return
	}
	if cached, err := os.ReadDir(m.downloadCacheDir()); err == nil {
		for _, entry := range cached {
			if entry.Name() != full && entry.Name() != partial {
				_ = os.RemoveAll(filepath.Join(m.downloadCacheDir(), entry.Name()))
			}
		}
	}
}

func (m *Manager) watchOfficialCacheProgress(ctx context.Context, cacheDir, version string, total int64, interval, stallTimeout time.Duration, onStall func()) {
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	startSz, startComplete := measureOfficialCacheDownload(cacheDir, version)
	initPhase := "downloading"
	initDownloaded := startSz
	if startComplete && startSz > 0 {
		initPhase = "extracting"
		if total > 0 {
			initDownloaded = total
		}
	}
	initial := calcProgress(initPhase, initDownloaded, total, 0)
	if initPhase == "downloading" && total > 0 && initial.Percent >= 100 {
		initial.Percent = 99.5
	}
	m.setProgress(ctx, "maa", &initial)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	now0 := time.Now()
	sampleAt := now0
	lastGrowthAt := now0
	sampleBytes, lastSentBytes, maxSeen := startSz, initDownloaded, startSz
	lastPhase := initPhase
	var lastBps int64

	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			sz, complete := measureOfficialCacheDownload(cacheDir, version)
			if sz > maxSeen {
				maxSeen = sz
				lastGrowthAt = now
			}
			phase := "downloading"
			downloaded := maxSeen
			if complete && downloaded > 0 {
				phase = "extracting"
				lastGrowthAt = now
				if total > 0 {
					downloaded = total
				}
			}
			if phase == "downloading" && stallTimeout > 0 && now.Sub(lastGrowthAt) >= stallTimeout {
				if onStall != nil {
					onStall()
				}
				return
			}
			dt := now.Sub(sampleAt).Seconds()
			if dt >= 2.0 || (downloaded > sampleBytes && dt >= 0.4) {
				delta := downloaded - sampleBytes
				if delta > 0 && dt > 0 {
					lastBps = int64(float64(delta) / dt)
				} else if dt >= 2.5 {
					lastBps = 0
				}
				if dt >= 2.5 {
					sampleAt = now
					sampleBytes = downloaded
				}
			}
			if phase == "extracting" {
				lastBps = 0
			}
			if downloaded != lastSentBytes || phase != lastPhase || dt >= 2.0 {
				p := calcProgress(phase, downloaded, total, lastBps)
				if phase == "downloading" && total > 0 && p.Percent >= 100 {
					p.Percent = 99.5
				}
				m.setProgress(ctx, "maa", &p)
				lastSentBytes = downloaded
				lastPhase = phase
			}
		}
	}
}
