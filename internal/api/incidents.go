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
		const size = 256 << 10
		b, _ := io.ReadAll(io.LimitReader(f, size+1))
		if len(b) > size {
			*cut = true
			b = b[:size]
		}
		return string(b)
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
	_ = json.Unmarshal([]byte(read(inc.EvidencePath, "meta.json", new(bool))), &v.Meta)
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
