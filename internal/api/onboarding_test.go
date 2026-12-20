package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestOnboarding(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := ServerConfig{Store: st, SimMode: true, ScreenUpstream: "http://127.0.0.1:8000"}
	srv, err := NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	call := func(body string, code int) domain.OnboardingStatus {
		t.Helper()
		method, path := "GET", "/api/v1/onboarding/status"
		if body != "" {
			method, path = "POST", "/api/v1/onboarding/state"
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != code {
			t.Fatalf("got %d: %s", rec.Code, rec.Body.String())
		}
		var result domain.OnboardingStatus
		if code == 200 {
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if result.TotalCount != 8 || len(result.Steps) != 8 || result.CheckedAt <= 0 {
				t.Fatal(result)
			}
		}
		return result
	}
	call("", 401)
	call(`{"dismissed":true}`, 401)
	cfg.DisableAuth = true
	srv, err = NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first := call("", 200)
	if first.CompletedCount != 5 || first.Dismissed || first.AllCompleted {
		t.Fatal(first)
	}
	for i, id := range []string{"panel_service", "docker_env", "android_kernel", "redroid_image", "maa_env", "arknights_apk", "game_login", "first_test_run"} {
		if first.Steps[i].ID != id || (i < 5 && first.Steps[i].Status != "done") {
			t.Fatal(first.Steps[i])
		}
	}
	for _, invalid := range []string{`null`, `{"dismissed":null}`, `{"dismissed":true}{}`, `{"timer":true}`, `{"gameLoggedIn":1}`} {
		call(invalid, 400)
	}
	call(`{"arknightsInstalled":true,"dismissed":true}`, 200)
	if result := call(`{"gameLoggedIn":true}`, 200); !result.Dismissed || result.CompletedCount != 7 {
		t.Fatal(result)
	}
	srv, err = NewServer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result := call("", 200); !result.Dismissed || result.CompletedCount != 7 {
		t.Fatal(result)
	}
	call(`{"dismissed":false,"gameLoggedIn":false,"arknightsInstalled":false}`, 200)
	if err := st.SetSetting(t.Context(), "update.installed", `{"versionCode":42}`); err != nil {
		t.Fatal(err)
	}
	if result := call("", 200); result.Dismissed || result.Steps[5].Status != "done" || result.CompletedCount != 6 {
		t.Fatal(result)
	}
	if err := st.SetSetting(t.Context(), "update.installed", `{"versionCode":0}`); err != nil {
		t.Fatal(err)
	}
	for _, status := range []domain.RunStatus{domain.RunFailed, domain.RunSucceeded} {
		if ok, err := st.InsertRun(t.Context(), domain.Run{ID: string(status), Origin: domain.OriginManual, Status: status}); err != nil || !ok {
			t.Fatal(ok, err)
		}
		result := call("", 200)
		want := 5
		if status == domain.RunSucceeded {
			want = 8
		}
		if result.CompletedCount != want || result.AllCompleted != (want == 8) {
			t.Fatal(result)
		}
	}
}

func TestOnboardingHostChecks(t *testing.T) {
	checks := map[string]string{}
	for _, id := range []string{"docker", "docker.compose", "docker.daemon", "binderfs", "binder", "hwbinder", "vndbinder", "memfd", "redroid.image", "maa.cli", "maa.resources"} {
		checks[id] = "pass"
	}
	if status := onboardingSteps(checks, false, nil, false, true); !status.AllCompleted || status.CompletedCount != 8 {
		t.Fatal(status)
	}
	// A guest may have working bind-mounted devices without a visible binderfs.
	checks["binderfs"] = "warn"
	if status := onboardingSteps(checks, false, nil, false, true); !status.AllCompleted {
		t.Fatal(status)
	}
	delete(checks, "redroid.image")
	checks["docker.daemon"] = "warn"
	checks["memfd"] = "warn"
	checks["maa.resources"] = "warn"
	status := onboardingSteps(checks, false, nil, false, true)
	if status.CompletedCount != 4 || status.Steps[1].Status != "blocked" || status.Steps[4].Status != "action" {
		t.Fatal(status)
	}
}
