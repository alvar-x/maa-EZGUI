package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/store"
	"github.com/maa-ezgui/maa-ezgui/internal/update"
)

func TestPanelUpdateRoutesAndPolicy(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	if err = st.SetSetting(ctx, "panel.settings", `{"maaAutoUpdate":false,"apkAutoUpdate":true,"webhookUrl":"https://example.org/private"}`); err != nil {
		t.Fatal(err)
	}
	m := update.New(update.Config{Store: st, PanelVersion: "v1", DataDir: t.TempDir(), Source: &update.SimUpdateSource{}})
	s, err := NewServer(ServerConfig{Store: st, Updates: m, Coordinator: &stubCoordinator{}, DisableAuth: true, ScreenUpstream: "http://127.0.0.1:8000"})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, body string, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/updates/"+path, strings.NewReader(body))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != code || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	request("PUT", "policy", "{}", 400)
	request("PUT", "policy", `{"panelAutoUpdate":true}`, 200)
	var snap update.UpdateStatusSnapshot
	if err = json.Unmarshal([]byte(request("GET", "status", "", 200)), &snap); err != nil || !snap.Panel.AutoUpdate || snap.Panel.CurrentVersion != "v1" || snap.Panel.HelperAvailable || snap.MAA.AutoUpdate || !snap.APK.AutoUpdate || snap.APK.ProbeState != "unknown" {
		t.Fatal(snap, err)
	}
	for _, tc := range []struct{ code, state string }{{"0", "absent"}, {"1", "installed"}} {
		if err := st.SetSetting(ctx, "sim.installed", tc.code); err != nil {
			t.Fatal(err)
		}
		body := request("POST", "apk/check", "{}", 200)
		if !strings.Contains(body, `"probeState":"`+tc.state+`"`) {
			t.Fatal(body)
		}
	}
	if ps := s.loadSettings(ctx); !ps.PanelAutoUpdate || ps.WebhookURL != "https://example.org/private" {
		t.Fatal("unexpected settings")
	}
	request("PUT", "policy", `{"panelAutoUpdate":false}`, 200)
	if s.loadSettings(ctx).PanelAutoUpdate {
		t.Fatal("panel policy not disabled")
	}
	t.Setenv("MAA_EZGUI_REPO", "../invalid")
	for _, op := range []string{"check", "apply"} {
		if !strings.Contains(request("POST", "panel/"+op, "{}", 400), "MAA_EZGUI_REPO") {
			t.Fatal(op)
		}
	}
}
