package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"golang.org/x/mod/semver"
)

const (
	panelHelperPath = "/opt/maa-ezgui/helpers/panel-update"
	panelHelperHint = "当前环境未安装面板更新助手，请管理员用新版 deploy/install.sh 安装并重启面板"
	panelAsset      = "maa-ezgui-linux-" + runtime.GOARCH + ".tar.gz"
	maxPanelSize    = 128 << 20
)

var (
	panelRepoPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	gitDescribeSuffix   = regexp.MustCompile(`-[0-9]+-g[0-9a-fA-F]+$`)
	panelVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

type PanelStatus struct {
	CurrentVersion  string            `json:"currentVersion"`
	LatestVersion   string            `json:"latestVersion"`
	State           string            `json:"state"`
	Progress        *TransferProgress `json:"progress"`
	HelperAvailable bool              `json:"helperAvailable"`
	Message         string            `json:"message"`
	ReleaseURL      string            `json:"releaseUrl"`
	AutoUpdate      bool              `json:"autoUpdate"`
}

// Match the fixed PATH in maa-ezgui-panel-update-helper.sh, not the service PATH.
func panelHelperProblem(helper string, dirs ...string) string {
	info, err := os.Lstat(helper)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return panelHelperHint
	}
	for _, dir := range dirs {
		if _, err := exec.LookPath(filepath.Join(dir, "systemd-run")); err == nil {
			return ""
		}
	}
	return "缺少 systemd-run，面板自更新不可用，请管理员检查 systemd 安装"
}

func (m *Manager) panelStatus(ctx context.Context) PanelStatus {
	m.panelMu.RLock()
	p := m.panel
	m.panelMu.RUnlock()
	if p.State == "" {
		p.State = "idle"
	}
	p.CurrentVersion = m.PanelVersion
	p.AutoUpdate, _ = m.policy(ctx, "panel")
	p.Progress = m.getProgress("panel")
	problem := panelHelperHint
	if m.panelHelper != nil {
		problem = ""
	} else if !m.SimMode && filepath.Clean(m.DataDir) == "/var/lib/maa-ezgui" {
		problem = panelHelperProblem(panelHelperPath, "/usr/bin", "/bin")
	}
	p.HelperAvailable = problem == ""
	if !p.HelperAvailable && p.State != "failed" {
		p.Message = problem
	}
	return p
}

func (m *Manager) setPanel(ctx context.Context, state, message string) {
	m.panelMu.Lock()
	m.panel.State, m.panel.Message = state, message
	m.panelMu.Unlock()
	m.publish(context.WithoutCancel(ctx))
}

func panelRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) > 4 {
		return http.ErrUseLastResponse
	}
	host := officialHost(req.URL)
	switch officialHost(via[0].URL) {
	case "api.github.com":
		if host == "api.github.com" {
			return nil
		}
	case "github.com":
		if host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com") {
			return nil
		}
	}
	return http.ErrUseLastResponse
}

// Release assets redirect to GitHub's signed CDN URLs. Never include these
// URLs (or proxy credentials) in errors sent to clients.
func (m *Manager) openPanel(ctx context.Context, raw string) (io.ReadCloser, error) {
	proxy, err := updateProxy(ctx, m.Store)
	if err != nil {
		return nil, errors.New("面板更新代理配置无效")
	}
	client := OfficialSource{}.officialHTTPClient(proxy, false)
	if m.panelTransport != nil {
		client.Transport = m.panelTransport
	}
	client.Timeout = 15 * time.Minute
	client.CheckRedirect = panelRedirect
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("面板更新请求失败，请检查网络和更新代理")
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub Releases HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// git describe suffixes identify local commits and working tree changes,
// not prereleases of the base tag. Preserve real prerelease identifiers.
func panelUpgradeAvailable(current, latest string) bool {
	current = gitDescribeSuffix.ReplaceAllString(strings.TrimSuffix(current, "-dirty"), "")
	return semver.Compare("v"+strings.TrimPrefix(latest, "v"), "v"+strings.TrimPrefix(current, "v")) > 0
}

func (m *Manager) discoverPanel(ctx context.Context) (Manifest, string, error) {
	repo := os.Getenv("MAA_EZGUI_REPO")
	if repo == "" {
		repo = "alvar-x/maa-EZGUI"
	}
	if !panelRepoPattern.MatchString(repo) {
		return Manifest{}, "", errors.New("无效的 MAA_EZGUI_REPO")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	body, err := m.openPanel(ctx, officialGitHubOrigin+"/repos/"+repo+"/releases/latest")
	if err != nil {
		return Manifest{}, "", err
	}
	defer body.Close()
	var release officialReleasePayload
	if err = json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&release); err != nil || !panelVersionPattern.MatchString(release.Tag) || !semver.IsValid("v"+strings.TrimPrefix(release.Tag, "v")) {
		return Manifest{}, "", errors.New("无效的面板发布版本")
	}
	base := "https://github.com/" + repo + "/releases/"
	link := base + "tag/" + release.Tag
	v := Manifest{Version: release.Tag}
	if !panelUpgradeAvailable(m.PanelVersion, v.Version) {
		return v, link, nil
	}
	download := base + "download/" + release.Tag + "/"
	var sums bool
	for _, a := range release.Assets {
		if a.Name != panelAsset && a.Name != "SHA256SUMS" {
			continue
		}
		if !strings.EqualFold(a.URL, download+a.Name) {
			return v, link, errors.New("无效的面板发布文件地址")
		}
		if a.Name == "SHA256SUMS" {
			sums = true
		} else {
			v.URL = download + panelAsset
			v.Size = a.Size
		}
	}
	if !sums {
		return v, link, errors.New("面板发布缺少 SHA256SUMS")
	}
	if v.Size <= 0 || v.Size > maxPanelSize {
		return v, link, errors.New("缺少对应架构的面板压缩包或大小无效")
	}
	checks, err := m.openPanel(ctx, download+"SHA256SUMS")
	if err != nil {
		return v, link, err
	}
	defer checks.Close()
	data, err := io.ReadAll(io.LimitReader(checks, 65537))
	if err != nil || len(data) > 65536 {
		return v, link, errors.New("无效的 SHA256SUMS")
	}
	for _, line := range strings.Split(string(data), "\n") {
		parts := strings.Fields(line)
		if len(parts) != 2 || strings.TrimPrefix(parts[1], "*") != panelAsset {
			continue
		}
		if v.SHA256 != "" || !validHex(parts[0], sha256.Size) {
			return v, link, errors.New("SHA256SUMS 面板摘要重复或无效")
		}
		v.SHA256 = strings.ToLower(parts[0])
	}
	if v.SHA256 == "" {
		return v, link, errors.New("SHA256SUMS 缺少对应面板压缩包的摘要")
	}
	return v, link, nil
}

func (m *Manager) checkPanel(ctx context.Context) error {
	if m.panelStatus(ctx).State == "applying" {
		return store.ErrConflict
	}
	m.setPanel(ctx, "checking", "")
	v, link, err := m.discoverPanel(ctx)
	m.panelMu.Lock()
	m.panel.LatestVersion, m.panel.ReleaseURL = v.Version, link
	m.panelMu.Unlock()
	if err != nil {
		m.setPanel(ctx, "failed", err.Error())
		return err
	}
	m.panelManifest = v
	if !panelUpgradeAvailable(m.PanelVersion, v.Version) {
		m.setPanel(ctx, "up_to_date", "")
	} else {
		m.setPanel(ctx, "available", "")
	}
	return nil
}

func (m *Manager) applyPanel(ctx context.Context, force bool) (err error) {
	p := m.panelStatus(ctx)
	if p.State == "applying" {
		return store.ErrConflict
	}
	if p.State != "available" && p.State != "waiting_idle" && p.State != "up_to_date" {
		if err = m.checkPanel(ctx); err != nil {
			return err
		}
		p = m.panelStatus(ctx)
	}
	if p.State == "up_to_date" || (!force && !p.AutoUpdate) {
		return nil
	}
	if !p.HelperAvailable {
		if force {
			return errors.New(p.Message)
		}
		return nil
	}
	v := m.panelManifest
	// A failed readiness check starts the previous binary again. Do not
	// automatically retry that same release on each startup.
	var attempted string
	m.read(ctx, "update.panel.attempted", &attempted)
	if !force && attempted == v.Version {
		m.setPanel(ctx, "available", "上次更新未生效，请检查服务日志后手动重试")
		return nil
	}
	defer func() {
		m.clearProgress(context.WithoutCancel(ctx), "panel")
		if err != nil {
			m.setPanel(ctx, "failed", err.Error())
		}
	}()
	if m.stagedPanel != v {
		m.setPanel(ctx, "downloading", "")
		if err = m.stagePanel(ctx, v); err != nil {
			return err
		}
		m.stagedPanel = v
	}
	if !force {
		if enabled, _ := m.policy(ctx, "panel"); !enabled {
			m.setPanel(ctx, "available", "")
			return nil
		}
	}
	if m.Coordinator == nil {
		return errors.New("面板更新缺少空闲检查")
	}
	release, err := m.Coordinator.AcquireUpdateSlot(ctx, "panel")
	if errors.Is(err, store.ErrConflict) {
		message := "任务或投屏正在运行，请空闲后重试"
		if p.AutoUpdate {
			message = "任务或投屏正在运行，下次定时检查时会重试"
		}
		m.setPanel(ctx, "waiting_idle", message)
		return nil
	}
	if err != nil {
		return err
	}
	if err = m.write(ctx, "update.panel.attempted", v.Version); err != nil {
		release()
		return err
	}
	m.setPanel(ctx, "applying", "正在切换版本并重启面板")
	// The requesting tab may disconnect during the switch.
	applyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	run := m.panelHelper
	if run == nil {
		run = runPanelHelper
	}
	if err = run(applyCtx, v.Version); err != nil {
		release()
		m.stagedPanel = Manifest{}
		_ = m.write(context.WithoutCancel(ctx), "update.panel.attempted", attempted)
		return errors.New("面板更新助手执行失败，请检查安装和服务日志")
	}
	// Keep the slot across the detached restart. Releasing it here would
	// immediately drain queued tasks into a process about to terminate.
	time.AfterFunc(2*time.Minute, func() {
		release()
		m.setPanel(context.Background(), "failed", "面板重启超时，请检查服务日志")
	})
	return nil
}

func runPanelHelper(ctx context.Context, version string) error {
	if !panelVersionPattern.MatchString(version) {
		return errors.New("无效的面板版本")
	}
	return exec.CommandContext(ctx, "/usr/bin/sudo", "-n", "--", panelHelperPath, "apply", version).Run()
}
