package incident

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestFailureAlert(t *testing.T) {
	dir := t.TempDir()
	inc := domain.Incident{Category: "task", Summary: "private details", AttemptID: "private", EvidencePath: "private"}
	for text, want := range map[string]string{"login successful": "task", "请重新登录": "login_expired", "LoginExpired": "login_expired", "mandatory update": "game_update_required", "客户端版本过低": "game_update_required"} {
		if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(strings.Repeat("x", 70000)+"\n"+text+" private"), 0600); err != nil {
			t.Fatal(err)
		}
		alert := failureAlert(inc, dir)
		b, _ := json.Marshal(alert)
		if alert.Category != want || strings.Contains(string(b), "private") {
			t.Fatalf("unexpected classification or disclosure for %q", text)
		}
	}
}
func TestMonitorRestartAndRecovery(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var now int64 = 100000
	insert := func(status domain.RunStatus, origin domain.RunOrigin) {
		now++
		ok, err := st.InsertRun(ctx, domain.Run{ID: fmt.Sprint(now), Status: status, Origin: origin, FinishedAt: &now})
		if err != nil || !ok {
			t.Fatal(err)
		}
	}
	check := func(gib uint64, want string) {
		t.Helper()
		free := gib << 30
		alerts, err := NewCollector(st, nil, nil).check(ctx, now, &free)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, a := range alerts {
			got = append(got, a.Category)
		}
		if strings.Join(got, ",") != want {
			t.Fatalf("%v want %s", got, want)
		}
	}
	insert("failed", "manual")
	insert("failed", "schedule")
	check(4, "low_disk")
	insert("cancelled", "manual")
	insert("expired", "manual")
	check(4, "")
	insert("expired", "schedule")
	insert("expired", "schedule")
	insert("failed", "manual")
	check(4, "consecutive_failures,schedule_skipped")
	insert("failed", "schedule")
	check(5, "")
	insert("succeeded", "manual")
	for range 3 {
		insert("failed", "schedule")
	}
	check(3, "consecutive_failures,low_disk")
	check(3, "")
}
