package update

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

const PackageName = "com.hypergryph.arknights.bilibili"
const reserve = 256 << 20

func allowedAPK(u *url.URL, testOrigin string) bool {
	if u.User != nil {
		return false
	}
	if testOrigin != "" && u.Scheme+"://"+u.Host == testOrigin {
		return true
	}
	if u.Scheme != "https" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "line1-h5-pc-api.biligame.com", "pkg.biligame.com", "d.biligame.com", "dl.hdslb.com", "ak.hypergryph.com", "dl.hypergryph.com":
		return true
	}
	return false
}

// Validate the actual socket address after DNS resolution. No environment
// proxy may re-resolve an APK redirect or bypass these checks.
func openAPK(ctx context.Context, raw, testOrigin string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil || !allowedAPK(req.URL, testOrigin) {
		return nil, errors.New("不受信的 APK 地址")
	}
	dial := net.Dialer{Timeout: 10 * time.Second}
	dial.Control = func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if testOrigin != "" && ip.IsLoopback() && strings.HasSuffix(testOrigin, "://"+address) {
			return nil
		}
		if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.To4() != nil && ip.To4()[0] == 100 && ip.To4()[1]&192 == 64 {
			return errors.New("禁止访问非公网 APK 来源")
		}
		return nil
	}
	cl := http.Client{Timeout: 30 * time.Minute, Transport: &http.Transport{DialContext: dial.DialContext, DisableKeepAlives: true, DisableCompression: true}, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || !allowedAPK(r.URL, testOrigin) {
			return errors.New("APK 重定向地址被拒绝")
		}
		return nil
	}}
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("APK HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

var apkVersion = regexp.MustCompile(`mrfz_([0-9]+(?:\.[0-9]+)+)_`)

func (s OfficialSource) discoverAPK(ctx context.Context) (Manifest, error) {
	origin := "https://line1-h5-pc-api.biligame.com"
	if s.testOrigin != "" {
		origin = s.testOrigin
	}
	body, err := openAPK(ctx, origin+"/game/detail/gameinfo?game_base_id=101772", s.testOrigin)
	if err != nil {
		return Manifest{}, err
	}
	defer body.Close()
	var response struct {
		Code *int `json:"code"`
		Data struct {
			Package     string `json:"android_pkg_name"`
			VersionCode int64  `json:"android_pkg_ver"`
			URL         string `json:"android_download_link"`
			Size        int64  `json:"android_pkg_size"`
			MD5         string `json:"android_sign"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&response); err != nil {
		return Manifest{}, err
	}
	d := response.Data
	u, err := url.Parse(d.URL)
	if response.Code == nil || *response.Code != 0 || d.Package != PackageName || d.VersionCode <= 0 ||
		d.Size <= 0 || d.Size > 8<<30 || !validHex(d.MD5, md5.Size) || err != nil || !allowedAPK(u, s.testOrigin) {
		return Manifest{}, errors.New("无效的 B 服 APK 元数据")
	}
	version := fmt.Sprintf("v%d", d.VersionCode)
	if match := apkVersion.FindStringSubmatch(filepath.Base(u.Path)); match != nil {
		version = match[1]
	}
	return Manifest{Version: version, VersionCode: d.VersionCode, URL: d.URL, MD5: strings.ToLower(d.MD5), Size: d.Size}, nil
}

type APKInfo struct {
	Package     string
	VersionCode int64
	ARM64       bool
}
type APKVerifier interface {
	Verify(context.Context, string) (APKInfo, error)
}
type AndroidVerifier struct{ CertSHA256 string }

var (
	signer        = regexp.MustCompile(`(?m)^Signer #[0-9]+ certificate SHA-256 digest: ([[:xdigit:]]{64})\s*$`)
	packageLine   = regexp.MustCompile(`(?m)^package: name='([^']+)' versionCode='([0-9]+)'`)
	installedCode = regexp.MustCompile(`\bversionCode=(\d+)`)
	installedName = regexp.MustCompile(`\bversionName=([^\s]+)`)
)

func (a AndroidVerifier) pin() string {
	return strings.ReplaceAll(strings.TrimSpace(a.CertSHA256), ":", "")
}

func (a AndroidVerifier) Ready() error {
	if !validHex(a.pin(), sha256.Size) {
		return errors.New("请配置 B 服签名证书 MAA_EZGUI_APK_CERT_SHA256")
	}
	for _, tool := range []string{"apksigner", "aapt"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("APK 验证需要 %s", tool)
		}
	}
	return nil
}

func (a AndroidVerifier) Verify(ctx context.Context, path string) (APKInfo, error) {
	var info APKInfo
	if err := a.Ready(); err != nil {
		return info, err
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		return info, err
	}
	defer z.Close()
	manifest := false
	for _, f := range z.File {
		if f.Name == "AndroidManifest.xml" && f.UncompressedSize64 > 0 {
			manifest = true
		}
		if strings.HasPrefix(f.Name, "lib/arm64-v8a/") && filepath.Dir(f.Name) == "lib/arm64-v8a" && strings.HasSuffix(f.Name, ".so") && f.UncompressedSize64 > 0 {
			info.ARM64 = true
		}
	}
	if !manifest || !info.ARM64 {
		return info, errors.New("APK 缺少清单或 arm64-v8a")
	}
	output, err := exec.CommandContext(ctx, "apksigner", "verify", "--verbose", "--print-certs", path).Output()
	if err != nil {
		return info, fmt.Errorf("APK 验签失败: %w", err)
	}
	certs := signer.FindAllSubmatch(output, -1)
	if len(certs) != 1 || !strings.EqualFold(a.pin(), string(certs[0][1])) {
		return info, errors.New("APK 证书不匹配")
	}
	output, err = exec.CommandContext(ctx, "aapt", "dump", "badging", path).Output()
	if err != nil {
		return info, fmt.Errorf("APK 清单解析失败: %w", err)
	}
	matches := packageLine.FindSubmatch(output)
	if len(matches) != 3 {
		return info, errors.New("无效 APK 清单")
	}
	info.Package = string(matches[1])
	info.VersionCode, err = strconv.ParseInt(string(matches[2]), 10, 64)
	if info.Package != PackageName {
		return info, errors.New("错误的 B 服包名")
	}
	return info, err
}

type APKInstaller interface {
	Installed(context.Context) (int64, string, error)
	FreeBytes(context.Context) (int64, error)
	Install(context.Context, string) error
}
type ADBInstaller struct{ Addr string }

func (a ADBInstaller) adb(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "adb", append([]string{"-s", a.Addr}, args...)...).Output()
	return string(out), err
}
func (a ADBInstaller) Installed(ctx context.Context) (int64, string, error) {
	out, err := a.adb(ctx, "shell", "dumpsys", "package", PackageName)
	if err != nil {
		return 0, "", err
	}
	code, name := installedCode.FindStringSubmatch(out), installedName.FindStringSubmatch(out)
	if len(code) != 2 || len(name) != 2 {
		return 0, "", errors.New("无法核验已安装 B 服版本")
	}
	n, err := strconv.ParseInt(code[1], 10, 64)
	return n, name[1], err
}
func (a ADBInstaller) FreeBytes(ctx context.Context) (int64, error) {
	out, err := a.adb(ctx, "shell", "df", "-k", "/data")
	if err != nil {
		return 0, err
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 4 {
		return 0, errors.New("无法读取 /data 余量")
	}
	n, err := strconv.ParseInt(fields[3], 10, 53)
	return n * 1024, err
}
func (a ADBInstaller) Install(ctx context.Context, path string) error {
	out, err := a.adb(ctx, "install", "-r", path)
	if err != nil {
		return err
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "Success") {
		return errors.New("adb install -r 未成功")
	}
	return nil
}
func (m *Manager) install(ctx context.Context, c *store.UpdateCandidate, v Manifest) (err error) {
	dir := filepath.Join(m.DataDir, "apk-staging")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	part, apk := filepath.Join(dir, c.ID+".part"), filepath.Join(dir, c.ID+".apk")
	defer func() {
		for _, path := range []string{part, apk} {
			if e := os.Remove(path); e != nil && !errors.Is(e, os.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
	}()
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return err
	}
	if stat.Bavail*uint64(stat.Bsize) < uint64(v.Size+reserve) {
		return errors.New("APK 暂存磁盘空间不足")
	}
	if err := m.transition(ctx, c, "streaming"); err != nil {
		return err
	}
	if err := m.download(ctx, "apk", v, part); err != nil {
		return err
	}
	p := calcProgress("verifying", v.Size, v.Size, 0)
	m.setProgress(ctx, "apk", &p)
	if err := m.transition(ctx, c, "verifying"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	info, err := m.Verifier.Verify(ctx, part)
	if err != nil {
		return err
	}
	if info.Package != PackageName || !info.ARM64 || info.VersionCode != v.VersionCode {
		return errors.New("APK 包名、ABI 或版本不匹配")
	}
	if err := os.Rename(part, apk); err != nil {
		return err
	}
	release, err := m.Coordinator.AcquireUpdateSlot(ctx, "apk")
	if err != nil {
		return err
	}
	defer release()
	if err := m.Device.BootAndWait(ctx); err != nil {
		return err
	}
	code, name, err := m.Installer.Installed(ctx)
	if err != nil {
		return err
	}
	if err := m.write(ctx, "update.installed", Manifest{VersionCode: code, Version: name}); err != nil {
		return err
	}
	if info.VersionCode <= code {
		return errors.New("APK 版本必须高于设备已安装版本")
	}
	free, err := m.Installer.FreeBytes(ctx)
	if err != nil {
		return err
	}
	if free < v.Size*2+reserve {
		return errors.New("设备 /data 空间不足")
	}
	ip := calcProgress("installing", v.Size, v.Size, 0)
	m.setProgress(ctx, "apk", &ip)
	if err := m.transition(ctx, c, "installing"); err != nil {
		return err
	}
	if err := m.Installer.Install(ctx, apk); err != nil {
		return err
	}
	code, name, err = m.Installer.Installed(ctx)
	if err != nil {
		return err
	}
	if code != info.VersionCode {
		return errors.New("安装后 versionCode 不匹配")
	}
	if err := m.write(ctx, "update.installed", Manifest{VersionCode: code, Version: name}); err != nil {
		return err
	}
	return m.transition(ctx, c, "active")
}
