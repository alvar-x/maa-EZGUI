package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

type IncidentDetail struct {
	Incident      domain.Incident       `json:"incident"`
	Attempt       *domain.Attempt       `json:"attempt"`
	Steps         []domain.StepResult   `json:"steps"`
	Interventions []domain.Intervention `json:"interventions"`
	Meta          any                   `json:"meta"`
	MAA           struct {
		Stdout    string `json:"stdout"`
		Stderr    string `json:"stderr"`
		InputTOML string `json:"inputToml"`
		Truncated bool   `json:"truncated"`
	} `json:"maa"`
	Android struct {
		Logcat    string `json:"logcat"`
		Truncated bool   `json:"truncated"`
	} `json:"android"`
	Visual struct {
		HasScreenshot bool   `json:"hasScreenshot"`
		ScreenshotURL string `json:"screenshotUrl"`
	} `json:"visual"`
}

// Resolve and open through an OS-enforced root, including every symlink hop.
func (s *Server) artifact(dir, name string) *os.File {
	if dir == "" || s.cfg.AttemptsDir == "" || strings.Contains("/"+dir+"/", "/../") {
		return nil
	}
	rel, err := filepath.Rel(s.cfg.AttemptsDir, dir)
	if filepath.IsAbs(s.cfg.AttemptsDir) && !filepath.IsAbs(dir) {
		rel, err = dir, nil
	}
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	root, err := os.OpenRoot(s.cfg.AttemptsDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.OpenFile(filepath.Join(rel, name), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil
	}
	return f
}

func (s *Server) handleIncident(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	inc, err := s.cfg.Store.GetIncident(ctx, r.PathValue("incidentId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	v := IncidentDetail{Incident: inc, Steps: []domain.StepResult{}, Interventions: []domain.Intervention{}}
	read := func(dir, name string, cut *bool) string {
		f := s.artifact(dir, name)
		if f == nil {
			return ""
		}
		defer f.Close()
		const head, tail = 64 << 10, 192 << 10
		size, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return ""
		}
		if size <= head+tail {
			b, _ := io.ReadAll(io.NewSectionReader(f, 0, size))
			return string(b)
		}
		*cut = true
		first, _ := io.ReadAll(io.NewSectionReader(f, 0, head))
		last, _ := io.ReadAll(io.NewSectionReader(f, size-tail, tail))
		first = trimTrailingPartialUTF8(first)
		last = trimLeadingPartialUTF8(last)
		return string(first) + "\n\n--- 日志过长，中间部分已省略（仅展示前 64 KiB 与后 192 KiB） ---\n\n" + string(last)
	}
	if inc.AttemptID != "" {
		a, err := s.cfg.Store.GetAttempt(ctx, inc.AttemptID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		v.Attempt = &a
		steps, err := s.cfg.Store.ListStepResults(ctx, a.ID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		v.Steps = append(v.Steps, steps...)
		v.Interventions, err = s.cfg.Store.ListInterventions(ctx, a.ID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if filepath.IsLocal(a.ID) && filepath.Base(a.ID) == a.ID && a.ID != "." {
			dir := filepath.Join(s.cfg.AttemptsDir, a.ID)
			v.MAA.Stdout = read(dir, "stdout.log", &v.MAA.Truncated)
			v.MAA.Stderr = read(dir, "stderr.log", &v.MAA.Truncated)
			v.MAA.InputTOML = read(dir, "input.toml", &v.MAA.Truncated)
		}
	}
	if f := s.artifact(inc.EvidencePath, "meta.json"); f != nil {
		_ = json.NewDecoder(io.LimitReader(f, 1<<20)).Decode(&v.Meta)
		f.Close()
	}
	v.Android.Logcat = read(inc.EvidencePath, "logcat.txt", &v.Android.Truncated)
	if f := s.artifact(inc.EvidencePath, "failure.png"); f != nil {
		f.Close()
		v.Visual.HasScreenshot = true
		v.Visual.ScreenshotURL = "/api/v1/incidents/" + url.PathEscape(inc.ID) + "/screenshot"
	}
	writeJSON(w, 200, v)
}
func (s *Server) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	inc, err := s.cfg.Store.GetIncident(r.Context(), r.PathValue("incidentId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	f := s.artifact(inc.EvidencePath, "failure.png")
	if f == nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, f)
}

func trimTrailingPartialUTF8(b []byte) []byte {
	for i := 0; i < utf8.UTFMax && len(b) > 0; i++ {
		r, size := utf8.DecodeLastRune(b)
		if r != utf8.RuneError || size != 1 {
			return b
		}
		// Only trim an incomplete multi-byte sequence at the cut boundary.
		if utf8.RuneStart(b[len(b)-1]) {
			return b[:len(b)-1]
		}
		b = b[:len(b)-1]
	}
	return b
}

func trimLeadingPartialUTF8(b []byte) []byte {
	for i := 0; i < utf8.UTFMax && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	return b
}
