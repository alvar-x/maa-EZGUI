// Package update stages releases independently of the live execution environment.
package update

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

type Manifest struct {
	Version     string `json:"version"`
	VersionCode int64  `json:"versionCode,omitempty"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	MD5         string `json:"md5,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Size        int64  `json:"size"`
}

func validHex(value string, size int) bool {
	if len(value) != 2*size {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (v Manifest) identity(kind string) (string, error) {
	if v.Version == "" || kind == "apk" && v.VersionCode <= 0 {
		return "", errors.New("无效更新版本")
	}
	return v.fileHash(kind)
}

func (v Manifest) fileHash(kind string) (string, error) {
	if v.Size <= 0 || v.Size > 8<<30 {
		return "", errors.New("无效更新文件大小")
	}
	if validHex(v.SHA256, sha256.Size) {
		return "sha256:" + v.SHA256, nil
	}
	if kind == "apk" && v.SHA256 == "" && validHex(v.MD5, md5.Size) {
		return "md5:" + v.MD5, nil
	}
	return "", errors.New("无效更新文件摘要")
}

type Source interface {
	Discover(context.Context, string) (Manifest, error)
	Open(context.Context, string, Manifest) (io.ReadCloser, error)
}

// HTTPSource uses administrator-provisioned HTTPS manifests. The MAA binary
// archive must share its trusted manifest origin. APK downloads have a separate
// fixed allowlist regardless of where the metadata is hosted.
type HTTPSource struct{ MAAURL, APKURL string }

func (s HTTPSource) endpoint(kind string) string {
	if kind == "apk" {
		return s.APKURL
	}
	return s.MAAURL
}

func publicDialer() *net.Dialer {
	dial := net.Dialer{Timeout: 10 * time.Second}
	dial.Control = func(_, address string, _ syscall.RawConn) error {
		host, _, splitErr := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if splitErr != nil || ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || (ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&192 == 64) {
			return errors.New("禁止访问非公网更新来源")
		}
		return nil
	}
	return &dial
}

func (s HTTPSource) get(ctx context.Context, kind, raw string) (io.ReadCloser, error) {
	base, err := url.Parse(s.endpoint(kind))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil {
		return nil, fmt.Errorf("请配置 %s HTTPS 更新清单", kind)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil || req.URL.Scheme != "https" || req.URL.Host != base.Host || req.URL.User != nil {
		return nil, errors.New("非受信更新来源")
	}
	dial := publicDialer()
	tr := &http.Transport{Proxy: nil, DisableKeepAlives: true, DialContext: dial.DialContext}
	cl := http.Client{Timeout: 15 * time.Minute, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("更新来源 HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
func (s HTTPSource) Discover(ctx context.Context, kind string) (Manifest, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var v Manifest
	r, err := s.get(ctx, kind, s.endpoint(kind))
	if err != nil {
		return v, err
	}
	defer r.Close()
	err = json.NewDecoder(io.LimitReader(r, 65536)).Decode(&v)
	// Only built-in discovery may select the CLI installer. Custom MAA
	// manifests always use the verified, same-origin archive path.
	v.Mode = ""
	return v, err
}
func (s HTTPSource) Open(ctx context.Context, kind string, v Manifest) (io.ReadCloser, error) {
	if kind == "apk" {
		return openAPK(ctx, v.URL, "")
	}
	return s.get(ctx, kind, v.URL)
}

type Slot interface {
	AcquireUpdateSlot(context.Context, string) (func(), error)
}
type Config struct {
	Store                        *store.Store
	Tasks                        *task.Service
	Coordinator                  Slot
	Device                       domain.DeviceAdapter
	Collector                    domain.IncidentCollector
	Publisher                    domain.EventPublisher
	DataDir, ADBAddr, CertSHA256 string
	SystemBinary                 string
	PanelVersion                 string
	SimMode                      bool
	Source                       Source
	Verifier                     APKVerifier
	Installer                    APKInstaller
	Now                          func() time.Time
}
type Manager struct {
	Config
	mu sync.Mutex

	panelMu                    sync.RWMutex
	panel                      PanelStatus
	panelManifest, stagedPanel Manifest                            // guarded by mu
	panelTransport             http.RoundTripper                   // test fixture
	panelHelper                func(context.Context, string) error // test fixture

	versionMu      sync.Mutex
	systemVersion  string
	versionChecked time.Time
	progressMu     sync.RWMutex
	progress       map[string]*TransferProgress
	stallTimeout   time.Duration // optional override for tests; defaults to officialInstallStallTimeout
}
type TransferProgress struct {
	Phase           string  `json:"phase"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Percent         float64 `json:"percent"`
	BytesPerSec     int64   `json:"bytesPerSec,omitempty"`
}
type Track struct {
	Kind          string                 `json:"kind"`
	AutoUpdate    bool                   `json:"autoUpdate"`
	DelaySec      int                    `json:"delaySec"`
	Status        string                 `json:"status"`
	Candidate     *store.UpdateCandidate `json:"candidate"`
	LastCheckedAt int64                  `json:"lastCheckedAt"`
	LastError     string                 `json:"lastError"`
	Progress      *TransferProgress      `json:"progress,omitempty"`
}
type MAAStatus struct {
	Track
	CurrentVersion  string   `json:"currentVersion"`
	PreviousVersion string   `json:"previousVersion"`
	CanRollback     bool     `json:"canRollback"`
	SkippedVersions []string `json:"skippedVersions"`
}
type APKStatus struct {
	Track
	PackageName          string               `json:"packageName"`
	ProbeState           domain.APKProbeState `json:"probeState"`
	InstalledVersionCode int64                `json:"installedVersionCode"`
	InstalledVersionName string               `json:"installedVersionName"`
}
type UpdateStatusSnapshot struct {
	Panel   PanelStatus             `json:"panel"`
	MAA     MAAStatus               `json:"maa"`
	APK     APKStatus               `json:"apk"`
	History []store.UpdateCandidate `json:"history"`
}
type settings struct {
	PanelAutoUpdate bool `json:"panelAutoUpdate"`
	MAA             bool `json:"maaAutoUpdate"`
	APK             bool `json:"apkAutoUpdate"`
	MAADelay        int  `json:"maaUpdateDelaySec"`
	APKDelay        int  `json:"apkUpdateDelaySec"`
}
type checkRecord struct {
	At    int64
	Error string
}

func New(cfg Config) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Source == nil {
		cfg.Source = HTTPSource{}
	}
	if cfg.SystemBinary == "" {
		cfg.SystemBinary = "/usr/local/bin/maa"
	}
	if cfg.ADBAddr == "" {
		cfg.ADBAddr = "127.0.0.1:5555"
	}
	if _, ok := cfg.Source.(*SimUpdateSource); ok {
		if cfg.Verifier == nil {
			cfg.Verifier = simVerifier{}
		}
		if cfg.Installer == nil {
			cfg.Installer = &simInstaller{st: cfg.Store}
		}
	}
	if cfg.Verifier == nil {
		cfg.Verifier = androidVerifier(cfg.Source, cfg.CertSHA256)
	}
	if cfg.Installer == nil {
		cfg.Installer = ADBInstaller{cfg.ADBAddr}
	}
	return &Manager{Config: cfg, progress: make(map[string]*TransferProgress)}
}

func (m *Manager) setProgress(ctx context.Context, kind string, p *TransferProgress) {
	m.progressMu.Lock()
	if m.progress == nil {
		m.progress = make(map[string]*TransferProgress)
	}
	if p == nil {
		delete(m.progress, kind)
	} else {
		cp := *p
		m.progress[kind] = &cp
	}
	m.progressMu.Unlock()
	m.publish(ctx)
}

func (m *Manager) clearProgress(ctx context.Context, kind string) {
	m.progressMu.Lock()
	_, existed := m.progress[kind]
	delete(m.progress, kind)
	m.progressMu.Unlock()
	if existed {
		m.publish(ctx)
	}
}

func (m *Manager) getProgress(kind string) *TransferProgress {
	m.progressMu.RLock()
	defer m.progressMu.RUnlock()
	p := m.progress[kind]
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}
func (m *Manager) read(ctx context.Context, key string, v any) {
	if raw, err := m.Store.GetSetting(ctx, key); err == nil {
		_ = json.Unmarshal([]byte(raw), v)
	}
}
func (m *Manager) write(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return m.Store.SetSetting(ctx, key, string(b))
}
func (m *Manager) policy(ctx context.Context, kind string) (bool, int) {
	ps := settings{MAA: true, APK: true, MAADelay: 3600, APKDelay: 3600}
	m.read(ctx, "panel.settings", &ps)
	if kind == "panel" {
		return ps.PanelAutoUpdate, 0
	}
	if kind == "apk" {
		return ps.APK, max(0, ps.APKDelay)
	}
	return ps.MAA, max(0, ps.MAADelay)
}
func (m *Manager) track(ctx context.Context, kind string) (Track, error) {
	t := Track{Kind: kind, Status: "idle"}
	t.AutoUpdate, t.DelaySec = m.policy(ctx, kind)
	var last checkRecord
	m.read(ctx, "update.check."+kind, &last)
	t.LastCheckedAt, t.LastError = last.At, last.Error
	t.Progress = m.getProgress(kind)
	c, err := m.Store.LatestUpdate(ctx, kind)
	if err == nil {
		t.Candidate = &c
		t.Status = c.Status
		if t.LastError == "" {
			t.LastError = c.Error
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return t, err
	}
	if last.Error != "" {
		t.Status = "failed"
	}
	return t, nil
}
func (m *Manager) Status(ctx context.Context) (UpdateStatusSnapshot, error) {
	var res UpdateStatusSnapshot
	res.Panel = m.panelStatus(ctx)
	var err error
	if res.MAA.Track, err = m.track(ctx, "maa"); err != nil {
		return res, err
	}
	if res.APK.Track, err = m.track(ctx, "apk"); err != nil {
		return res, err
	}
	res.APK.PackageName = PackageName
	installed := domain.APKInstallation{ProbeState: domain.APKUnknown}
	m.read(ctx, "update.installed", &installed)
	res.APK.ProbeState = installed.ProbeState
	res.APK.InstalledVersionCode, res.APK.InstalledVersionName = installed.VersionCode, installed.Version
	res.MAA.SkippedVersions = []string{}
	m.read(ctx, "update.skipped_versions", &res.MAA.SkippedVersions)
	id, err := m.current()
	if err != nil {
		return res, err
	}
	res.MAA.CurrentVersion = m.version(ctx, id)
	if c, err := m.Store.UpdateByID(ctx, id); err == nil && c.PreviousID != "" && c.Status != "rolled_back" && m.validRelease(c.PreviousID) {
		res.MAA.CanRollback = true
		res.MAA.PreviousVersion = m.version(ctx, c.PreviousID)
	}
	history, err := m.Store.UpdateHistory(ctx)
	if err != nil {
		return res, err
	}
	dismissed := map[string]int64{}
	m.read(ctx, "update.dismissed_history", &dismissed)
	res.History = make([]store.UpdateCandidate, 0, len(history))
	for _, item := range history {
		if dismissedAt, ok := dismissed[item.ID]; ok && item.UpdatedAt <= dismissedAt {
			continue
		}
		res.History = append(res.History, item)
	}
	return res, nil
}

func (m *Manager) DismissHistory(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 128 {
		return errors.New("无效的更新审计记录 ID")
	}
	dismissed := map[string]int64{}
	m.read(ctx, "update.dismissed_history", &dismissed)
	dismissAt := m.Now().UnixMilli()
	if c, err := m.Store.UpdateByID(ctx, id); err == nil && c.UpdatedAt > dismissAt {
		dismissAt = c.UpdatedAt
	}
	dismissed[id] = dismissAt
	if history, err := m.Store.UpdateHistory(ctx); err == nil {
		present := make(map[string]struct{}, len(history)+1)
		present[id] = struct{}{}
		for _, item := range history {
			present[item.ID] = struct{}{}
		}
		for k := range dismissed {
			if _, ok := present[k]; !ok {
				delete(dismissed, k)
			}
		}
	}
	if err := m.write(ctx, "update.dismissed_history", dismissed); err != nil {
		return err
	}
	m.publish(ctx)
	return nil
}
func (m *Manager) publish(ctx context.Context) {
	if m.Publisher != nil {
		if snap, err := m.Status(ctx); err == nil {
			m.Publisher.Publish("update.status_changed", snap)
		}
	}
}
func (m *Manager) transition(ctx context.Context, c *store.UpdateCandidate, status string) error {
	c.Status, c.UpdatedAt = status, m.Now().UnixMilli()
	if status != "failed" {
		c.Error = ""
	}
	if err := m.Store.SaveUpdate(ctx, *c); err != nil {
		return err
	}
	m.publish(ctx)
	return nil
}

func (m *Manager) discover(ctx context.Context, kind string) (v Manifest, identity string, err error) {
	defer func() {
		if err != nil && kind == "apk" {
			err = fmt.Errorf("APK 清单查询失败：%w", safeAPKError(err))
		}
	}()
	v, err = m.Source.Discover(ctx, kind)
	if err != nil {
		return v, "", err
	}
	u, err := url.Parse(v.URL)
	if err != nil || u == nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return v, "", errors.New("无效更新下载地址")
	}
	if digest, prefixed := strings.CutPrefix(v.SHA256, "sha256:"); prefixed && digest != "" {
		v.SHA256 = digest
	}
	v.SHA256 = strings.ToLower(v.SHA256)
	v.MD5 = strings.ToLower(v.MD5)
	identity, err = v.identity(kind)
	return v, identity, err
}

func (m *Manager) Check(ctx context.Context, kind string) error {
	if !m.mu.TryLock() {
		return store.ErrConflict
	}
	defer m.mu.Unlock()
	return m.check(ctx, kind)
}
func (m *Manager) check(ctx context.Context, kind string) (err error) {
	if kind == "panel" {
		return m.checkPanel(ctx)
	}
	if kind != "maa" && kind != "apk" {
		return errors.New("invalid update kind")
	}
	now := m.Now().UnixMilli()
	defer func() {
		record := checkRecord{At: now}
		if err != nil {
			record.Error = err.Error()
		}
		save := context.WithoutCancel(ctx)
		err = errors.Join(err, m.write(save, "update.check."+kind, record))
		m.publish(save)
	}()
	v, hash, err := m.discover(ctx, kind)
	if err != nil {
		return err
	}
	var current, known bool
	if kind == "apk" {
		if err := m.pruneAPKCache(apkCacheKey(v)); err != nil {
			return err
		}
		installed, err := m.probeAPK(ctx)
		if err != nil {
			return err
		}
		known = installed.ProbeState != domain.APKUnknown
		current = installed.ProbeState == domain.APKInstalled && v.VersionCode <= installed.VersionCode
	} else if v.Mode == officialCLI {
		id, err := m.current()
		if err != nil {
			return err
		}
		var version string
		if id == "system" {
			version = m.systemCoreVersion(ctx, true)
		} else {
			version = m.version(ctx, id)
		}
		known = version != "system"
		current = known && sameCoreVersion(version, v.Version)
	}
	c, err := m.Store.UpdateByHash(ctx, kind, hash)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	raw, _ := json.Marshal(v)
	if c.ID != "" {
		// An upstream may withdraw a newer candidate during observation.
		// Select only the identity returned by this successful check.
		latest, err := m.Store.LatestUpdate(ctx, kind)
		if err != nil {
			return err
		}
		changed := latest.ID != c.ID || c.Manifest != string(raw)
		c.Manifest = string(raw)
		if current && c.Status != "active" {
			c.Status, c.Error, changed = "active", "", true
		} else if known && !current && c.Status == "active" {
			c.Status, changed = "observing", true
		}
		if changed {
			c.UpdatedAt = max(now, latest.UpdatedAt+1)
			return m.Store.SaveUpdate(ctx, c)
		}
		return nil
	}
	if kind == "maa" {
		if previous, err := m.Store.LatestUpdate(ctx, kind); err == nil && previous.Status == "ready" && strings.HasPrefix(previous.ID, "upd-") && filepath.Base(previous.ID) == previous.ID {
			if err := os.RemoveAll(filepath.Join(m.root(), "staging", previous.ID)); err != nil {
				return err
			}
		}
	}
	_, delay := m.policy(ctx, kind)
	c = store.UpdateCandidate{ID: "upd-" + uuid.NewString(), Kind: kind, Version: v.Version, IdentityHash: hash, Manifest: string(raw), FirstSeenAt: now, EligibleAt: now + int64(delay)*1000}
	if current {
		return m.transition(ctx, &c, "active")
	}
	if err = m.transition(ctx, &c, "discovered"); err != nil {
		return err
	}
	return m.transition(ctx, &c, "observing")
}
func (m *Manager) Apply(ctx context.Context, kind string, forceNow bool) error {
	if !m.mu.TryLock() {
		return store.ErrConflict
	}
	defer m.mu.Unlock()
	// Tick already probes under the same lock. A standalone automatic apply
	// must not authorize a download from a previous check or process.
	if kind == "apk" && !forceNow {
		if _, err := m.probeAPK(ctx); err != nil {
			return err
		}
		m.publish(ctx)
	}
	return m.apply(ctx, kind, forceNow)
}
func (m *Manager) apply(ctx context.Context, kind string, force bool) error {
	if kind == "panel" {
		return m.applyPanel(ctx, force)
	}
	c, err := m.Store.LatestUpdate(ctx, kind)
	if errors.Is(err, store.ErrNotFound) && force {
		if err := m.check(ctx, kind); err != nil {
			return err
		}
		c, err = m.Store.LatestUpdate(ctx, kind)
	}
	if err != nil {
		return err
	}
	if !filepath.IsLocal(c.ID) || c.ID == "." || filepath.Base(c.ID) != c.ID {
		return errors.New("invalid candidate id")
	}
	if !force {
		if c.Status == "active" {
			return nil
		}
		auto, _ := m.policy(ctx, kind)
		var skip []string
		m.read(ctx, "update.skipped_versions", &skip)
		if !auto || m.Now().UnixMilli() < c.EligibleAt || slices.Contains(skip, c.IdentityHash) || c.Status == "failed" || c.Status == "rolled_back" {
			return nil
		}
	}
	var v Manifest
	if err := json.Unmarshal([]byte(c.Manifest), &v); err != nil {
		return err
	}
	if hash, err := v.identity(kind); err != nil || hash != c.IdentityHash {
		return errors.New("候选清单校验失败")
	}
	if kind != "apk" && c.Status == "active" {
		return nil
	}
	// Missing local prerequisites are recoverable. Leave the candidate
	// eligible for a later tick without creating an update incident.
	if kind == "apk" {
		if c.Status == "active" {
			installed, err := m.probeAPK(ctx)
			if err != nil {
				return err
			}
			m.publish(ctx)
			if installed.ProbeState == domain.APKUnknown {
				return errAPKUnknown
			}
			if v.VersionCode < installed.VersionCode {
				return errors.New("禁止降级已安装的 APK")
			}
			if v.VersionCode == installed.VersionCode {
				return nil
			}
			if err := m.transition(ctx, &c, "observing"); err != nil {
				return err
			}
		}
		if !force {
			var installed domain.APKInstallation
			m.read(ctx, "update.installed", &installed)
			if installed.ProbeState != domain.APKInstalled || installed.VersionCode <= 0 || installed.VersionCode >= v.VersionCode {
				return nil
			}
		}
		if verifier, ok := m.Verifier.(interface{ Ready() error }); ok {
			if err := verifier.Ready(); err != nil {
				return err
			}
		}
		if verifier, ok := m.Verifier.(AndroidVerifier); ok && verifier.official && verifier.CertSHA256 == "" {
			// Cached candidates may predate a switch from a custom manifest.
			fresh, hash, err := m.discover(ctx, "apk")
			if err != nil {
				return err
			}
			if hash != c.IdentityHash || fresh.VersionCode != v.VersionCode || fresh.Size != v.Size {
				if err := m.pruneAPKCache(apkCacheKey(fresh)); err != nil {
					return err
				}
				return errors.New("B 服官方清单已变化，请重新检查更新")
			}
			v = fresh
		}
	} else if _, sim := m.Source.(*SimUpdateSource); !sim && (!force || v.Mode == officialCLI) {
		// A manually supplied complete bundle can bootstrap its own CLI.
		if _, err := exec.LookPath(m.SystemBinary); err != nil {
			return errors.New("未找到可执行的 maa-cli，请检查 MAA_EZGUI_MAA_BIN")
		}
	}
	defer m.clearProgress(context.WithoutCancel(ctx), kind)
	if kind == "maa" {
		err = m.activate(ctx, &c, v)
	} else {
		err = m.install(ctx, &c, v, force)
	}
	if err == nil {
		return nil
	}
	cleanup := context.WithoutCancel(ctx)
	if errors.Is(err, store.ErrConflict) {
		if kind == "apk" {
			_ = m.transition(cleanup, &c, "observing")
		}
		return err
	}
	c.Error = err.Error()
	if c.Status != "activating" {
		_ = m.transition(cleanup, &c, "failed")
	}
	if m.Collector != nil {
		_, _ = m.Collector.Collect(cleanup, domain.IncidentCollectRequest{Category: "update_" + kind, UpdateID: c.ID, Severity: "error", Summary: c.Error, AttemptDir: filepath.Join(m.DataDir, "attempts", c.ID)})
	}
	return err
}

func (m *Manager) Tick(ctx context.Context) {
	if m.mu.TryLock() {
		_ = m.pruneAPKCache("")
		m.mu.Unlock()
	}
	for _, kind := range []string{"maa", "apk", "panel"} {
		if auto, _ := m.policy(ctx, kind); !auto {
			continue
		}
		if !m.mu.TryLock() {
			return
		}
		if err := m.check(ctx, kind); err == nil {
			_ = m.apply(ctx, kind, false)
		}
		m.mu.Unlock()
	}
}
func (m *Manager) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		m.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (v Manifest) downloadDigest(kind string) (hash.Hash, string) {
	// Bilibili provides MD5 for transport integrity. AndroidVerifier
	// checks the APK signature and any configured certificate pin.
	if kind == "apk" && v.SHA256 == "" {
		return md5.New(), v.MD5
	}
	return sha256.New(), v.SHA256
}

func (m *Manager) download(ctx context.Context, kind string, v Manifest, dest string) error {
	if _, err := v.fileHash(kind); err != nil {
		return err
	}
	var input io.ReadCloser
	var err error
	if kind == "panel" {
		input, err = m.openPanel(ctx, v.URL)
	} else {
		input, err = m.Source.Open(ctx, kind, v)
	}
	if err != nil {
		return err
	}
	defer input.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	hash, expected := v.downloadDigest(kind)
	pw := &progressWriter{
		total:  v.Size,
		now:    time.Now,
		emit:   func(p TransferProgress) { m.setProgress(ctx, kind, &p) },
		window: 400 * time.Millisecond,
	}
	pw.emitNow()
	n, err := io.Copy(io.MultiWriter(out, hash, pw), io.LimitReader(input, v.Size+1))
	pw.finish()
	if err = errors.Join(err, out.Sync(), out.Close(), ctx.Err()); err != nil {
		return err
	}
	if n != v.Size || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
		return errors.New("更新文件大小或摘要不匹配")
	}
	return nil
}

type progressWriter struct {
	total     int64
	written   int64
	lastBytes int64
	lastEmit  time.Time
	window    time.Duration
	now       func() time.Time
	emit      func(TransferProgress)
}

func (pw *progressWriter) Write(p []byte) (int, error) {
	n := len(p)
	pw.written += int64(n)
	now := pw.now()
	if pw.lastEmit.IsZero() || now.Sub(pw.lastEmit) >= pw.window {
		pw.flush(now)
	}
	return n, nil
}

func (pw *progressWriter) emitNow() {
	now := pw.now()
	pw.lastEmit = now
	pw.lastBytes = pw.written
	pw.emit(calcProgress("downloading", pw.written, pw.total, 0))
}

func (pw *progressWriter) flush(now time.Time) {
	var bps int64
	if !pw.lastEmit.IsZero() {
		if dt := now.Sub(pw.lastEmit).Seconds(); dt > 0 {
			delta := pw.written - pw.lastBytes
			if delta > 0 {
				bps = int64(float64(delta) / dt)
			}
		}
	}
	pw.lastEmit = now
	pw.lastBytes = pw.written
	pw.emit(calcProgress("downloading", pw.written, pw.total, bps))
}

func (pw *progressWriter) finish() {
	pw.flush(pw.now())
}

func calcProgress(phase string, downloaded, total, bps int64) TransferProgress {
	if downloaded < 0 {
		downloaded = 0
	}
	pct := -1.0
	if total > 0 {
		clamped := min(downloaded, total)
		pct = float64(clamped) * 100 / float64(total)
		if pct > 100 {
			pct = 100
		}
		downloaded = clamped
	}
	return TransferProgress{
		Phase:           phase,
		DownloadedBytes: downloaded,
		TotalBytes:      total,
		Percent:         pct,
		BytesPerSec:     max(0, bps),
	}
}
