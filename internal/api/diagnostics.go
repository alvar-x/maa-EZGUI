package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

// Only export aggregates and known labels. Incident fields, command output and
// log lines can all contain credentials, even outside conventional key names.
type diagnosticReport struct {
	Review   string                   `json:"review"`
	Category string                   `json:"category"`
	Resolved bool                     `json:"resolved"`
	Versions map[string]string        `json:"versions"`
	Doctor   map[string]string        `json:"doctor"`
	Logs     map[string]diagnosticLog `json:"logs"`
	Hints    []string                 `json:"hints"`
}

type diagnosticLog struct {
	Available bool           `json:"available"`
	Truncated bool           `json:"truncated"`
	Lines     int            `json:"lines"`
	Matches   map[string]int `json:"matchingLines,omitempty"`
}

var diagnosticVersion = regexp.MustCompile(`^v?[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,4}(-dev)?$`)

func (d *diagnosticReport) addChecks(checks doctor.Report) {
	for _, c := range checks {
		switch c.ID {
		case "binderfs", "binder", "hwbinder", "vndbinder", "memfd", "docker", "docker.compose", "docker.daemon", "redroid.image", "maa.cli", "maa.bundle", "maa.resources":
		default:
			continue
		}
		switch c.Status {
		case "pass", "warn", "fail":
			d.Doctor[c.ID] = c.Status
		default:
			continue
		}
		if c.Status == "pass" && (c.ID == "maa.cli" || c.ID == "maa.bundle") {
			version := strings.TrimPrefix(c.Detail, "releases/")
			if diagnosticVersion.MatchString(version) {
				d.Versions[c.ID] = version
			}
		}
	}
}

var diagnosticRules = []struct {
	key, hint string
	pattern   *regexp.Regexp
}{
	{"timeout", "检查设备是否已启动，确认任务是否超时。", regexp.MustCompile(`timeout|timed out|deadline exceeded`)},
	{"connection", "检查容器状态和 ADB 连接。", regexp.MustCompile(`connection refused|device offline|adb offline|device not ready|redroid dns|failed to connect|no devices|device not found`)},
	{"permissions", "请管理员核对服务账号和设备访问权限。", regexp.MustCompile(`permission denied|operation not permitted|unauthorized`)},
	{"storage", "检查可用磁盘空间。", regexp.MustCompile(`no space left|disk full`)},
	{"resources", "检查 MAA 安装和资源版本。", regexp.MustCompile(`no such file|executable file not found|missing maa step|failed to load|maa (setup|incomplete) \(exit|invalid bundle id|invalid release target`)},
	{"task", "检查游戏登录状态和失败步骤的任务参数。", regexp.MustCompile(`task failure|task failed|taskchainerror|maa task(_summary)? \(exit`)},
	{"interrupted", "检查服务重启记录和任务中断原因。", regexp.MustCompile(`interrupted active attempt|context canceled|signal: killed`)},
}

func diagnosticMatches(line string, counts map[string]int) {
	line = strings.ToLower(line)
	for _, rule := range diagnosticRules {
		if rule.pattern.MatchString(line) {
			counts[rule.key]++
		}
	}
}

func (s *Server) diagnosticLog(dir, name string) diagnosticLog {
	f := s.artifact(dir, name)
	if f == nil {
		return diagnosticLog{}
	}
	defer f.Close()
	const limit = 256 << 10
	info, err := f.Stat()
	if err != nil {
		return diagnosticLog{}
	}
	data, err := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-limit), limit))
	if err != nil {
		return diagnosticLog{}
	}
	log := diagnosticLog{Available: true, Truncated: info.Size() > limit, Matches: map[string]int{}}
	for line := range strings.Lines(string(data)) {
		log.Lines++
		diagnosticMatches(line, log.Matches)
	}
	return log
}

func (s *Server) handleDiagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	inc, err := s.cfg.Store.GetIncident(r.Context(), r.PathValue("incidentId"))
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, 404, map[string]string{"error": "incident_not_found"})
		return
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "incident_unavailable"})
		return
	}
	d := diagnosticReport{
		Review:   "仅供本地排查，分享前请人工复核脱敏内容。",
		Category: "other",
		Resolved: inc.ResolvedAt != nil,
		Versions: map[string]string{"panel": "unknown"},
		Doctor:   map[string]string{},
		Logs:     map[string]diagnosticLog{"logcat": s.diagnosticLog(inc.EvidencePath, "logcat.txt")},
	}
	switch inc.Category {
	case "device_boot", "device_shutdown", "device_screen", "update_apk", "update_maa", "boot", "setup", "cancelled", "process", "task", "task_summary", "incomplete", "execution", "simulated", "interrupted":
		d.Category = inc.Category
	}
	if diagnosticVersion.MatchString(s.cfg.Version) || s.cfg.Version == "dev" {
		d.Versions["panel"] = s.cfg.Version
	}
	if id := inc.AttemptID; filepath.IsLocal(id) && filepath.Base(id) == id && id != "." {
		dir := filepath.Join(s.cfg.AttemptsDir, id)
		d.Logs["stdout"] = s.diagnosticLog(dir, "stdout.log")
		d.Logs["stderr"] = s.diagnosticLog(dir, "stderr.log")
	}
	matches := map[string]int{}
	diagnosticMatches(inc.Summary, matches)
	for _, log := range d.Logs {
		for key, n := range log.Matches {
			matches[key] += n
		}
	}
	for _, rule := range diagnosticRules {
		if matches[rule.key] > 0 {
			d.Hints = append(d.Hints, rule.hint)
		}
	}
	if len(d.Hints) == 0 {
		d.Hints = []string{"请在故障中心核对失败步骤、设备状态和当前游戏画面。"}
	}
	if s.cfg.SimMode {
		d.Doctor["status"] = "simulated"
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
		defer cancel()
		cfg := s.cfg.Doctor
		cfg.Panel = true
		d.addChecks(doctor.Run(ctx, cfg))
		if ctx.Err() != nil {
			d.Doctor["status"] = "timeout"
		}
	}

	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	entry, err := z.Create("report.json")
	if err == nil {
		enc := json.NewEncoder(entry)
		enc.SetIndent("", "  ")
		err = enc.Encode(d)
	}
	if closeErr := z.Close(); err != nil || closeErr != nil {
		writeJSON(w, 500, map[string]string{"error": "diagnostics_unavailable"})
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="maa-ezgui-diagnostics.zip"`)
	_, _ = w.Write(buf.Bytes())
}
