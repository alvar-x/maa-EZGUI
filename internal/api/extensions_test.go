package api

import (
	"encoding/json"
	"maps"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestRecognitionFromLatestAttempt(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := t.Context()
	dir := t.TempDir()
	s, err := NewServer(ServerConfig{Store: st, AttemptsDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/v1/extensions/icons/items/30012", "/api/v1/extensions/catalog", "/api/v1/extensions/copilot/123", "/api/v1/runs/r/recognition"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 401 {
			t.Fatal(path, rec.Code)
		}
	}
	if _, err := st.InsertRun(ctx, domain.Run{ID: "r", Origin: "manual", Status: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateAttempt(ctx, domain.Attempt{ID: "a", RunID: "r", Status: "succeeded", BundleID: "system"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "a"), 0700); err != nil {
		t.Fatal(err)
	}
	log := strings.Repeat("unrelated log line\n", 130000) + `Depot: {
  "what": "DepotInfo",
  "details": {
    "done": true,
    "data": "{\"30011\":42,\"4001\":1123000,\"4003\":18000}"
  }
}
OperBox: {"what":"OperBoxInfo","details":{"done":true,"own_opers":[{"name":"测试","level":23}]}}
RecruitResult: ★★★★ 近战位, 支援
`
	if err := os.WriteFile(filepath.Join(dir, "a", "stderr.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	get := func() recognition {
		req := httptest.NewRequest("GET", "/", nil)
		req.SetPathValue("runId", "r")
		rec := httptest.NewRecorder()
		s.handleRecognition(rec, req)
		var got recognition
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
			t.Fatal(rec.Body.String())
		}
		return got
	}
	got := get()
	if got.Depot["30011"] != 42 || len(got.Operators) != 1 || strings.Join(got.Tags, ",") != "近战位,支援" {
		t.Fatalf("%+v", got)
	}
	if got.Depot["4001"] != 1123000 || len(got.ExactCurrencies) != 0 {
		t.Fatal(got)
	}
	hud := filepath.Join(dir, "a", maa.HUDArtifact)
	if err := os.WriteFile(hud, []byte(`{"4001":1123789,"4003":18532,"4002":35,"30011":99,"7003":5,"7004":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	got = get()
	if !maps.Equal(got.Depot, map[string]int{"4001": 1123789, "4003": 18532, "4002": 35, "30011": 42, "7003": 5, "7004": 2}) ||
		!slices.Equal(got.ExactCurrencies, []string{"4001", "4003", "4002"}) || len(got.Operators) != 1 || len(got.Tags) != 2 {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(hud, []byte(`{"4001":123,"4003":18034}`), 0600); err != nil {
		t.Fatal(err)
	}
	got = get()
	if got.Depot["4001"] != 1123000 || got.Depot["4003"] != 18034 || !slices.Equal(got.ExactCurrencies, []string{"4003"}) {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "stderr.log"), []byte(`Depot: {"what":"DepotInfo","details":{"done":false,"data":"{}"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := get(); got.Depot != nil || got.ExactCurrencies != nil {
		t.Fatal(got)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "stderr.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	s.cfg.SimMode = true
	if got := get(); !got.Sim || got.Depot != nil || got.Operators != nil || got.Tags != nil {
		t.Fatal(got)
	}
}
func TestIncompleteRecognition(t *testing.T) {
	var got recognition
	got.parse(strings.NewReader(`Depot: {"what":"DepotInfo","details":{"done":false,"data":"{\"x\":1}"}}
OperBox: {"what":"OperBoxInfo","details":{"done":true,"own_opers":[
`))
	if got.Depot != nil || got.Operators != nil {
		t.Fatal(got)
	}
}
func TestExtensionCatalogBattleData(t *testing.T) {
	for _, tc := range []struct {
		name, data  string
		professions map[string]string
		indices     map[string]int
	}{
		{"missing", "", map[string]string{}, map[string]int{}},
		{"malformed", `{"chars":{"a":{"profession":"MEDIC"},"b":{"sortIndex":"bad"}}}`, map[string]string{}, map[string]int{}},
		{"valid", `{"chars":{"char_002_amiya":{"profession":"CASTER","sortIndex":16}}}`,
			map[string]string{"char_002_amiya": "CASTER"}, map[string]int{"char_002_amiya": 16}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.data != "" {
				if err := os.WriteFile(filepath.Join(dir, "battle_data.json"), []byte(tc.data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c := readCatalog(dir)
			if c.Professions == nil || c.SortIndex == nil || !maps.Equal(c.Professions, tc.professions) || !maps.Equal(c.SortIndex, tc.indices) {
				t.Fatal(c)
			}
		})
	}
}

func TestExtensionCatalog(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "tasks/MiniGame"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, data := range map[string]string{"recruitment.json": `{"operators":[{"name":"测试","rarity":4,"tags":["治疗"]}]}`, "item_index.json": `{"1":{"name":"材料"}}`, "tasks/MiniGame/event.json": `{"MiniGame@Event@Begin":{"doc":"入口"},"MiniGame@Event@End":{},"Other@Begin":{}}`} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := readCatalog(dir)
	if len(c.Games) != 1 || c.Games["MiniGame@Event@Begin"] != "入口" || len(c.Operators) != 1 || c.Items["1"] != "材料" {
		t.Fatal(c)
	}
	for _, bad := range []string{"0", "../1", "https://example.org", "1?test", "1s"} {
		if codePattern.MatchString(bad) {
			t.Fatal(bad)
		}
	}
}

func TestMergeHUDValidation(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		want     int
		accepted bool
	}{
		{`{"4001":1122500}`, 1122500, true},
		{`{"4001":1123999}`, 1123999, true},
		{`{"4001":1122499}`, 1123000, false},
		{`{"4001":1124000}`, 1123000, false},
		{`{"4001":-1}`, 1123000, false},
		{`{"4001":null}`, 1123000, false},
		{`{"4001":1123500.5}`, 1123000, false},
		{`{"4001":1123500`, 1123000, false},
		{`{"4001":1123500} junk`, 1123000, false},
		{`{"4001":1123500}` + strings.Repeat(" ", 1024), 1123000, false},
	} {
		got := recognition{Depot: map[string]int{"4001": 1123000}}
		got.mergeHUD(strings.NewReader(tc.raw))
		if got.Depot["4001"] != tc.want || slices.Contains(got.ExactCurrencies, "4001") != tc.accepted {
			t.Errorf("%q = %+v", tc.raw, got)
		}
	}
	got := recognition{Depot: map[string]int{"4001": 12345, "4002": 30, "4003": 0}}
	got.mergeHUD(strings.NewReader(`{"4001":12346,"4002":31,"4003":0}`))
	if got.Depot["4001"] != 12345 || got.Depot["4002"] != 30 || !slices.Equal(got.ExactCurrencies, []string{"4003"}) {
		t.Fatal(got)
	}
}

func TestMergePermitCounts(t *testing.T) {
	got := recognition{Depot: map[string]int{"4001": 12345}}
	got.mergeHUD(strings.NewReader(`{"7003":0,"7004":-1}`))
	got.mergeHUD(strings.NewReader(`{"7003":null,"7004":1000000000}`))
	if !maps.Equal(got.Depot, map[string]int{"4001": 12345, "7003": 0}) || len(got.ExactCurrencies) != 0 {
		t.Fatal(got)
	}
}
