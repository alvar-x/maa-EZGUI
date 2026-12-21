// Package doctor collects read-only, shareable installation diagnostics.
package doctor

import (
	"context"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
)

type Config struct {
	ListenAddr, DataDir, ComposeDir, ADBAddr, ScreenUpstream, MAABinary string
	// Panel checks only onboarding prerequisites, through the restricted service helper.
	Panel bool
}

type inspector struct {
	probes
	ctx      context.Context
	cfg      Config
	category string
	report   Report
}

func Run(ctx context.Context, cfg Config) Report { return inspect(ctx, cfg, local()) }

func inspect(ctx context.Context, cfg Config, p probes) Report {
	d := inspector{ctx: ctx, cfg: cfg, probes: p}
	if cfg.Panel {
		d.binder()
		d.panelDocker()
		d.maa()
		return d.report
	}
	d.host()
	d.binder()
	d.docker()
	d.android()
	d.maa()
	d.category = "Disk space"
	d.disk("data", cfg.DataDir)
	d.disk("compose", cfg.ComposeDir)
	d.ports()
	d.permissions()
	return d.report
}

func (d *inspector) add(id, status, summary, detail, hint string) {
	d.report = append(d.report, Check{ID: id, Category: d.category, Status: status, Summary: summary, Detail: detail, Hint: hint})
}

func (d *inspector) check(id string, ok bool, severity, good, bad, hint string) {
	if ok {
		d.add(id, pass, good, "", "")
		return
	}
	d.add(id, severity, bad, "", hint)
}

var release = regexp.MustCompile(`^[0-9]{1,3}\.[0-9]{1,3}(\.[0-9]{1,4})?`)
var toolVersion = regexp.MustCompile(`(?i)^(?:(?:Docker|Docker Compose|Android Debug Bridge|maa|maa-cli) )?(?:version )?v?([0-9]{1,3}\.[0-9]{1,3}(?:\.[0-9]{1,4})?)(?:[ ,+\r\n-]|$)`)
var bundleVersion = regexp.MustCompile(`^releases/v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,4}$`)

func (d *inspector) host() {
	d.category = "Host"
	status := pass
	if d.os != "linux" || (d.arch != "amd64" && d.arch != "arm64") {
		status = fail
	}
	d.add("platform", status, d.os+"/"+d.arch, "", "")
	k, _ := d.read("/proc/sys/kernel/osrelease")
	kernel := release.FindString(string(k))
	d.check("kernel", kernel != "", warn, "Linux "+kernel, "Kernel release unavailable", "")
	virt, _ := d.run(d.ctx, "systemd-detect-virt")
	container, _ := d.read("/run/systemd/container")
	cgroup, _ := d.read("/proc/1/cgroup")
	switch {
	case strings.TrimSpace(virt) == "lxc" || strings.TrimSpace(string(container)) == "lxc" || strings.Contains(string(cgroup), "lxc"):
		d.add("virtualization", pass, "LXC detected", "check device passthrough", "")
	case strings.TrimSpace(virt) == "none":
		d.add("virtualization", pass, "No virtualization detected", "", "")
	case strings.TrimSpace(virt) != "" || len(container) > 0:
		d.add("virtualization", pass, "Virtual machine or container detected", "", "")
	default:
		d.add("virtualization", warn, "Virtualization unknown", "", "")
	}
	d.check("gpu", d.exists("/dev/dri"), warn, "DRI present for host GPU mode", "DRI unavailable", "Use guest GPU mode and remove the DRI mount.")
}

func (d *inspector) binder() {
	d.category = "BinderFS and memfd"
	filesystems, _ := d.read("/proc/filesystems")
	supported := false
	for _, field := range strings.Fields(string(filesystems)) {
		if field == "binder" {
			supported = true
		}
	}
	d.check("binderfs", supported, warn, "BinderFS supported", "BinderFS not detected", "Check binder_linux support or legacy binder devices.")
	for _, name := range []string{"binder", "hwbinder", "vndbinder"} {
		status, summary, hint := fail, "Binder device missing", "Load binder_linux and provision all three binderfs devices on the host."
		for _, base := range []string{"/dev/binderfs/", "/dev/"} {
			if info, err := d.stat(base + name); err == nil && info.Mode()&fs.ModeCharDevice != 0 {
				status, summary, hint = pass, base+name, ""
				if base == "/dev/" {
					hint = "Use the legacy device as the Compose mount source."
				}
				break
			}
		}
		d.add(name, status, summary, "", hint)
	}
	d.check("memfd", d.memfd(), warn, "memfd support detected", "memfd_create failed", "Check CONFIG_MEMFD_CREATE and container permissions.")
}

func (d *inspector) version(id, name, arg, severity, hint string) bool {
	args := strings.Fields(arg)
	out, ok := d.run(d.ctx, name, args...)
	if !ok {
		d.add(id, severity, "Version unavailable", "", hint)
		return false
	}
	v := ""
	if m := toolVersion.FindStringSubmatch(out); m != nil {
		v = m[1]
	}
	d.add(id, pass, "Version command succeeded", v, "")
	return true
}

func (d *inspector) panelDocker() {
	d.category = "Docker and Compose"
	const helper = "/opt/maa-ezgui/helpers/docker"
	// A successful ps also proves that the CLI, plugin and local daemon work.
	_, ok := d.run(d.ctx, helper, "compose", "--profile", "web", "ps", "--services", "--status", "running")
	for _, id := range []string{"docker", "docker.compose", "docker.daemon"} {
		d.check(id, ok, warn, "Compose reachable", "Compose unavailable", "Check the restricted Docker helper.")
	}
	if ok {
		_, ok = d.run(d.ctx, helper, "check-redroid-image")
	}
	d.check("redroid.image", ok, warn, "Configured image present", "Image unavailable", "Check the Redroid image.")
}

// Read only a literal image reference. Never evaluate the Compose environment
// or expose its contents in a shareable report.
var redroidImageLine = regexp.MustCompile(`^(?:export\s+)?REDROID_IMAGE\s*=\s*["']?([A-Za-z0-9][A-Za-z0-9._/:@-]*)["']?\s*(?:#.*)?$`)

func (d *inspector) redroidImage() string {
	image := "erstt/redroid:13.0.0_ndk_ChromeOS"
	data, err := d.read(filepath.Join(d.cfg.ComposeDir, ".env"))
	if err == nil {
		for line := range strings.Lines(string(data)) {
			if match := redroidImageLine.FindStringSubmatch(strings.TrimSpace(line)); match != nil {
				image = match[1]
			}
		}
	}
	return image
}

func (d *inspector) docker() {
	d.category = "Docker and Compose"
	d.version("docker", "docker", "--version", fail, "Install Docker Engine.")
	d.version("docker.compose", "docker", "compose version", fail, "Install the Docker Compose plugin.")
	d.check("compose.file", d.exists(filepath.Join(d.cfg.ComposeDir, "docker-compose.yml")), warn, "Compose file present", "Compose file unavailable", "Install the reference Compose stack.")
	if _, ok := d.run(d.ctx, "docker", "info", "--format", "{{.ServerVersion}}"); !ok {
		d.add("docker.daemon", warn, "Local daemon inaccessible", "", "Check Docker as administrator. The service uses /opt/maa-ezgui/helpers/docker and must stay outside the docker group.")
		return
	}
	d.add("docker.daemon", pass, "Local daemon reachable", "", "")
	for _, s := range []struct{ name, image string }{{"redroid", d.redroidImage()}, {"ws-scrcpy", "maa-ezgui-ws-scrcpy:1.19-ws8"}} {
		_, image := d.run(d.ctx, "docker", "image", "inspect", "--format", "{{.Id}}", "--", s.image)
		d.check(s.name+".image", image, warn, "Reference image present", "Reference image unavailable", "Custom image tags may differ.")
		_, container := d.run(d.ctx, "docker", "container", "inspect", "--format", "{{.Id}}", s.name)
		d.check(s.name+".container", container, warn, "Container present", "Container absent", "Normal before on-demand startup or after shutdown.")
	}
}

func (d *inspector) android() {
	d.category = "Android tools"
	d.version("adb", "adb", "version", fail, "Install Android platform tools.")
	for _, name := range []string{"aapt", "apksigner"} {
		d.check(name, d.executable(name), warn, "Available", "Optional tool missing", "Only required for verified Bilibili APK auto-update with MAA_EZGUI_APK_CERT_SHA256.")
	}
}

func (d *inspector) maa() {
	d.category = "MAA CLI and bundle"
	current := filepath.Join(d.cfg.DataDir, "maa", "current")
	target, err := d.link(current)
	managed := err == nil && d.executable(filepath.Join(current, "bin", "maa"))
	if d.cfg.Panel {
		data := maa.DefaultDataDir()
		if err == nil {
			data = filepath.Join(current, "data")
		}
		ready := d.exists(filepath.Join(data, "lib", "libMaaCore.so")) &&
			(d.exists(filepath.Join(data, "resource", "tasks", "tasks.json")) || d.exists(filepath.Join(data, "resource", "tasks.json")))
		d.check("maa.resources", ready, warn, "Core and resources present", "Core or resources missing", "Install MaaCore and resources.")
	}
	switch {
	case managed:
		detail := "target redacted"
		if bundleVersion.MatchString(target) {
			detail = target
		}
		d.add("maa.bundle", pass, "Managed executable present", detail, "")
	case err == nil:
		d.add("maa.bundle", fail, "Managed link has no executable", "", "Check the current release.")
	default:
		d.add("maa.bundle", warn, "Managed link unavailable", "", "A system CLI can be used instead.")
	}
	if !d.executable(d.cfg.MAABinary) {
		d.add("maa.cli", warn, "System CLI unavailable", "", "Install maa-cli or configure a managed bundle.")
		return
	}
	d.version("maa.cli", d.cfg.MAABinary, "--version", warn, "Check the system maa-cli installation.")
}

func (d *inspector) disk(name, path string) {
	n, err := d.available(path)
	id := "disk." + name
	if err != nil {
		d.add(id, warn, "Free space unavailable", "", "Check filesystem permissions.")
		return
	}
	const gib = 1 << 30
	status, hint := pass, ""
	if n < 5*gib {
		status, hint = warn, "Allow at least 5 GiB for images and updates."
	}
	if n < 3*gib/2 {
		status = fail
	}
	d.add(id, status, "Available space", fmt.Sprintf("%.2f GiB", float64(n)/gib), hint)
}

// Only listen sockets count. Linux prints all-zero addresses for both
// IPv4 and IPv6 wildcard binds, irrespective of native byte order.
func listeners(tables ...[]byte) map[int]bool {
	out := map[int]bool{}
	for _, table := range tables {
		for _, line := range strings.Split(string(table), "\n") {
			f := strings.Fields(line)
			if len(f) < 4 || f[3] != "0A" {
				continue
			}
			host, port, ok := strings.Cut(f[1], ":")
			n, err := strconv.ParseUint(port, 16, 16)
			if !ok || err != nil || (len(host) != 8 && len(host) != 32) {
				continue
			}
			out[int(n)] = out[int(n)] || strings.Trim(host, "0") == ""
		}
	}
	return out
}

func (d *inspector) ports() {
	d.category = "Ports and health"
	v4, e4 := d.read("/proc/net/tcp")
	v6, e6 := d.read("/proc/net/tcp6")
	if e4 != nil || e6 != nil {
		d.add("listeners", warn, "Listener inspection incomplete", "", "Check procfs access.")
	}
	ports := listeners(v4, v6)
	screen := ""
	if u, err := url.Parse(d.cfg.ScreenUpstream); err == nil {
		port := u.Port()
		if port == "" {
			port = "80"
			if u.Scheme == "https" || u.Scheme == "wss" {
				port = "443"
			}
		}
		screen = net.JoinHostPort(u.Hostname(), port)
	}
	for _, s := range []struct{ name, addr string }{{"panel", d.cfg.ListenAddr}, {"adb", d.cfg.ADBAddr}, {"screen", screen}} {
		host, port, err := net.SplitHostPort(s.addr)
		n, parseErr := strconv.ParseUint(port, 10, 16)
		id := "port." + s.name
		if err != nil || parseErr != nil || n == 0 || strings.ContainsAny(host, "@/?#") {
			d.add(id, warn, "Invalid endpoint", "", "Check the configured address.")
			continue
		}
		if host == "" || host == "0.0.0.0" {
			host = "127.0.0.1"
		} else if host == "::" {
			host = "::1"
		}
		addr := net.JoinHostPort(host, port)
		wild, seen := ports[int(n)]
		detail := "TCP " + port
		if seen {
			detail += ", listening"
		}
		up := d.tcp(d.ctx, addr)
		switch {
		case wild && s.name != "panel":
			d.add(id, warn, "Wildcard listener", detail, "Bind to loopback only.")
		case up:
			d.add(id, pass, "Reachable", detail, "")
		case s.name == "panel":
			d.add(id, warn, "Panel unreachable", detail, "Normal before installation.")
		default:
			d.add(id, warn, "Unreachable", detail, "Normal while the on-demand device is asleep.")
		}
		if up && s.name == "panel" {
			for _, path := range []string{"live", "ready"} {
				d.check("health."+path, d.health(d.ctx, addr, path), fail, "HTTP 200", "Health probe failed", "Check the panel service and port conflicts.")
			}
		}
	}
}

func (d *inspector) permissions() {
	d.category = "Permissions and systemd"
	groups, ok := d.run(d.ctx, "id", "-Gn", "maa-ezgui")
	if !ok {
		d.add("service.user", warn, "Service account unavailable", "", "Run the installer.")
	} else {
		member := false
		for _, group := range strings.Fields(groups) {
			if group == "docker" {
				member = true
			}
		}
		d.check("service.user", !member, fail, "Service account outside docker group", "Service account in docker group", "Remove docker membership and use the restricted helper.")
	}
	for _, f := range []struct {
		id, path string
		mode     fs.FileMode
	}{
		{"helper", "/opt/maa-ezgui/helpers/docker", 0755},
		{"helper.panel-update", "/opt/maa-ezgui/helpers/panel-update", 0755},
		{"sudoers", "/etc/sudoers.d/maa-ezgui", 0440},
	} {
		info, err := d.stat(f.path)
		if err != nil {
			d.add(f.id, warn, "Missing or inaccessible", "", "Check as administrator.")
			continue
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		safe := ok && stat.Uid == 0 && stat.Gid == 0 && info.Mode() == f.mode
		d.check(f.id, safe, fail, "Ownership and mode correct", "Unsafe ownership or mode", fmt.Sprintf("Require root:root %04o and a regular file.", f.mode))
	}
	if !d.executable("systemctl") {
		d.add("systemd", warn, "systemctl unavailable", "", "")
		return
	}

	const unit = "maa-ezgui.service"
	_, active := d.run(d.ctx, "systemctl", "is-active", "--quiet", unit)
	d.check(unit, active, warn, "Active", "Inactive or unavailable", "Check the installed panel service.")
}
