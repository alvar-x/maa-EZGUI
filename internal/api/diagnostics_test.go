package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/doctor"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestDiagnosticsDownload(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	dir := t.TempDir()
	s, err := NewServer(ServerConfig{Store: st, SimMode: true, AttemptsDir: dir, Version: "0.1.0-dev", Commit: "private-commit"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertRun(ctx, domain.Run{ID: "run", Origin: "manual", Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAttempt(ctx, domain.Attempt{ID: "private-attempt", RunID: "run", Status: "failed"}); err != nil {
		t.Fatal(err)
	}
	evidence := filepath.Join(dir, "private-attempt", "evidence")
	if err := os.MkdirAll(evidence, 0700); err != nil {
		t.Fatal(err)
	}
	const secret = "token=private-key user=alice host=192.0.2.9 /home/example"
	for path, content := range map[string]string{
		"evidence/logcat.txt": "permission denied " + secret + "\n" + strings.Repeat("x", 256<<10) + "disk full",
		"evidence/meta.json":  "private-meta", "evidence/failure.png": "private-image",
		"input.toml": "private-config", "stderr.log": secret + "\nconnection refused\n", "stdout.log": "private-output",
	} {
		if err := os.WriteFile(filepath.Join(dir, "private-attempt", path), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.InsertIncident(ctx, domain.Incident{ID: "private-id", AttemptID: "private-attempt", Category: "private-category", Summary: "deadline exceeded " + secret, EvidencePath: evidence}); err != nil {
		t.Fatal(err)
	}
	session := httptest.NewRecorder()
	token, err := s.auth.IssueSession(ctx, session, httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	get := func(id string, authenticated bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/v1/incidents/"+id+"/diagnostics", nil)
		if authenticated {
			req.AddCookie(session.Result().Cookies()[0])
		}
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("got %d want %d", rec.Code, want)
		}
		return rec
	}
	get("private-id", false, 401)
	get("missing", true, 404)
	rec := get("private-id", true, 200)
	if rec.Header().Get("Content-Type") != "application/zip" || rec.Header().Get("Content-Disposition") != `attachment; filename="maa-ezgui-diagnostics.zip"` || !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Fatal(rec.Header())
	}
	z, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if len(z.File) != 1 || z.File[0].Name != "report.json" {
		t.Fatal("unexpected archive entries")
	}
	f, err := z.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"private", "alice", "192.0.2.9", "/home", dir, token, "permission denied", "connection refused", "deadline exceeded", "input.toml", "failure.png"} {
		if bytes.Contains(b, []byte(v)) {
			t.Fatal("sensitive report data")
		}
	}
	var d diagnosticReport
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if d.Category != "other" || d.Doctor["status"] != "simulated" || d.Versions["panel"] != "0.1.0-dev" || !strings.Contains(d.Review, "复核") || len(d.Hints) != 3 {
		t.Fatal(d)
	}
	if !d.Logs["logcat"].Truncated || d.Logs["logcat"].Matches["storage"] != 1 || d.Logs["stderr"].Matches["connection"] != 1 || d.Logs["stdout"].Lines != 1 {
		t.Fatal(d.Logs)
	}
}

func TestDiagnosticsDoctorAllowlist(t *testing.T) {
	d := diagnosticReport{Doctor: map[string]string{}, Versions: map[string]string{}}
	d.addChecks(doctor.Report{
		{ID: "private-name", Status: "pass"},
		{ID: "binder", Status: "private-status"},
		{ID: "maa.cli", Status: "pass", Detail: "0.7.8", Hint: "private-hint"},
		{ID: "maa.bundle", Status: "pass", Detail: "releases/v1.2.3-private", Summary: "private-summary"},
	})
	b, err := json.Marshal(d)
	if err != nil || bytes.Contains(b, []byte("private")) || len(d.Doctor) != 2 || len(d.Versions) != 1 || d.Versions["maa.cli"] != "0.7.8" {
		t.Fatal(d, err)
	}
}
