package maa_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/maa"
	"github.com/maa-ezgui/maa-ezgui/internal/task"
)

// TestRealMAADryRunAll17Schemas exercises the real maa-cli + MaaCore binary when installed locally.
// Skips cleanly in environments without maa-cli / MaaCore.
func TestRealMAADryRunAll17Schemas(t *testing.T) {
	maaBin, err := exec.LookPath("maa")
	if err != nil {
		t.Skip("maa binary not found in PATH; skipping real maa-cli dry-run test")
	}
	home, _ := os.UserHomeDir()
	dataDir := filepath.Join(home, ".local", "share", "maa")
	if _, err := os.Stat(filepath.Join(dataDir, "lib", "libMaaCore.so")); err != nil {
		t.Skipf("libMaaCore.so not found in %s; skipping real maa-cli dry-run test", dataDir)
	}

	reg, err := task.LoadRegistry()
	if err != nil {
		t.Fatalf("LoadRegistry: %v", err)
	}
	comp := task.NewCompiler(reg)

	userDir := t.TempDir()
	for _, sub := range []string{"infrast", "copilot", "tasks", "videos"} {
		if err := os.MkdirAll(filepath.Join(userDir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Minimal dummy JSON / video files referenced by file-based tasks.
	if err := os.WriteFile(filepath.Join(userDir, "infrast", "normal.json"), []byte(`{"plans":[{"name":"p1","rooms":{}}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "copilot", "1-7.json"), []byte(`{"stage_name":"1-7","opers":[],"actions":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "copilot", "sss.json"), []byte(`{"type":"SSS","stage_name":"日达诺夫园区","opers":[],"actions":[],"tool_men":{},"stages":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "copilot", "paradox.json"), []byte(`{"stage_name":"mem_angel_1","opers":[{"name":"能天使","skill":1}],"actions":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "videos", "demo.mp4"), []byte("dummy"), 0600); err != nil {
		t.Fatal(err)
	}

	// Stage a pinned managed bundle pointing to the locally installed maa-cli + MaaCore
	// with frozen hot-update files so all 19 dry-runs execute 100% offline against loopback.
	bundleRoot := t.TempDir()
	relDir := filepath.Join(bundleRoot, "releases", "local-test")
	if err := os.MkdirAll(filepath.Join(relDir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(relDir, "cache", "resource", "tasks"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(maaBin, filepath.Join(relDir, "bin", "maa")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dataDir, filepath.Join(relDir, "data")); err != nil {
		t.Fatal(err)
	}
	tasksJSON, err := os.ReadFile(filepath.Join(dataDir, "resource", "tasks", "tasks.json"))
	if err != nil {
		t.Fatalf("read resource tasks.json: %v", err)
	}
	for _, relPath := range []string{
		"resource/tasks/tasks.json",
		"resource/platform_diff/iOS/resource/tasks/tasks.json",
		"resource/global/YoStarEN/resource/tasks/tasks.json",
		"resource/global/YoStarJP/resource/tasks/tasks.json",
		"resource/global/YoStarKR/resource/tasks/tasks.json",
		"resource/global/txwy/resource/tasks/tasks.json",
	} {
		dst := filepath.Join(relDir, "cache", filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, tasksJSON, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(relDir, "cache", "StageActivityV2.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(relDir, "manifest.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("releases/local-test", filepath.Join(bundleRoot, "current")); err != nil {
		t.Fatal(err)
	}

	execCLI := maa.NewCLIExecutor(maa.CLIConfig{
		BundleRoot:    bundleRoot,
		SystemBinary:  maaBin,
		SystemDataDir: dataDir,
		UserFilesDir:  userDir,
		ADBAddress:    "127.0.0.1:5555",
	})

	cases := []struct {
		name  string
		steps []domain.StepInstance
	}{
		{
			name: "StartUp",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "StartUp", Enabled: true,
				Params: map[string]any{"client_type": "Bilibili", "start_game_enabled": true, "account_name": ""},
			}},
		},
		{
			name: "Recruit_CalculateOnly",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Recruit", Enabled: true,
				Params: map[string]any{"refresh": false, "select": []any{}, "confirm": []any{}, "times": 0, "set_time": false, "expedite": false},
			}},
		},
		{
			name: "Recruit",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Recruit", Enabled: true,
				Params: map[string]any{"refresh": true, "select": []any{4, 5}, "confirm": []any{3, 4}, "times": 4, "set_time": true, "expedite": false, "skip_robot": true, "extra_tags_mode": 0},
			}},
		},
		{
			name: "Infrast_Default",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Infrast", Enabled: true,
				Params: map[string]any{"mode": 0, "facility": []any{"Mfg", "Trade", "Power", "Control", "Reception", "Office", "Dorm"}, "drones": "Money", "threshold": 0.3, "replenish": true, "dorm_notstationed_enabled": true, "dorm_trust_enabled": true},
			}},
		},
		{
			name: "Infrast_Custom10000",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Infrast", Enabled: true,
				Params: map[string]any{"mode": 10000, "filename": "normal.json", "plan_index": 0, "threshold": 0.3, "replenish": true},
			}},
		},
		{
			name: "Fight",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Fight", Enabled: true,
				Params: map[string]any{"stage": "1-7", "medicine": 0, "expiring_medicine": 1, "stone": 0, "times": 5, "series": 0, "report_to_penguin": false},
			}},
		},
		{
			name: "Mall",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Mall", Enabled: true,
				Params: map[string]any{"shopping": true, "buy_first": []any{"招聘许可", "龙门币"}, "blacklist": []any{"加急许可"}, "force_shopping_if_credit_full": true, "only_buy_discount": false},
			}},
		},
		{
			name: "Award",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Award", Enabled: true,
				Params: map[string]any{"award": true, "mail": true, "recruit": false, "orundum": false, "mining": false, "specialaccess": false},
			}},
		},
		{
			name: "RemainingSanity",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "RemainingSanity", Enabled: true,
				Params: map[string]any{"stage": "", "series": 0},
			}},
		},
		{
			name: "Roguelike_Phantom",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Roguelike", Enabled: true,
				Params: map[string]any{"theme": "Phantom", "mode": 0, "starts_count": 10, "investment_enabled": true, "investments_count": 999, "stop_when_investment_full": false, "squad": "指挥分队", "roles": "取长补短", "core_char": "维什戴尔", "use_support": false, "use_nonfriend_support": false, "refresh_trader_with_dice": false},
			}},
		},
		{
			name: "Roguelike_JieGarden_Mode4",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Roguelike", Enabled: true,
				Params: map[string]any{"theme": "JieGarden", "mode": 4, "starts_count": 5, "squad": "特勤分队", "roles": "取长补短", "core_char": "维什戴尔", "collectible_mode_start_list": []any{"hot_water", "ticket"}, "collectible_mode_shopping": true, "collectible_mode_squad": "特勤分队"},
			}},
		},
		{
			name: "Reclamation",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Reclamation", Enabled: true,
				Params: map[string]any{"theme": "Tales", "mode": 1, "tools_to_craft": []any{"荧光棒"}, "increment_mode": 0, "num_craft_batches": 8},
			}},
		},
		{
			name: "Copilot",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Copilot", Enabled: true,
				Params: map[string]any{"filename": filepath.Join(userDir, "copilot", "1-7.json"), "loop_times": 1, "use_sanity_potion": false, "formation": true, "formation_index": 0, "add_trust": false, "ignore_requirements": false, "support_unit_usage": 0},
			}},
		},
		{
			name: "SSSCopilot",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "SSSCopilot", Enabled: true,
				Params: map[string]any{"filename": filepath.Join(userDir, "copilot", "sss.json"), "loop_times": 1},
			}},
		},
		{
			name: "ParadoxCopilot",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "ParadoxCopilot", Enabled: true,
				Params: map[string]any{"filename": filepath.Join(userDir, "copilot", "paradox.json")},
			}},
		},
		{
			name: "Depot",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Depot", Enabled: true,
				Params: map[string]any{},
			}},
		},
		{
			name: "OperBox",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "OperBox", Enabled: true,
				Params: map[string]any{},
			}},
		},
		{
			name: "Custom",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "Custom", Enabled: true,
				Params: map[string]any{"task_names": []any{"MiniGame@PixelPaint@Begin"}},
			}},
		},
		{
			name: "VideoRecognition",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "VideoRecognition", Enabled: true,
				Params: map[string]any{"filename": filepath.Join(userDir, "videos", "demo.mp4")},
			}},
		},
		{
			name: "CloseDown",
			steps: []domain.StepInstance{{
				ID: "s1", DefinitionID: "CloseDown", Enabled: true,
				Params: map[string]any{"client_type": "Bilibili"},
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := comp.CompileVisual(domain.VisualTaskPayload{
				SchemaVersion: 2,
				PostAction:    "release",
				Steps:         tc.steps,
			})
			if err != nil {
				t.Fatalf("CompileVisual: %v", err)
			}
			if tc.name == "Recruit_CalculateOnly" {
				for _, want := range []string{"times = 0", "select = []", "confirm = []", "refresh = false", "set_time = false"} {
					if !strings.Contains(compiled.TOML, want) {
						t.Fatalf("missing %s: %s", want, compiled.TOML)
					}
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			out, err := execCLI.DryRun(ctx, compiled.TOML)
			if err != nil {
				t.Fatalf("DryRun failed: %v\n--- TOML ---\n%s\n--- OUTPUT ---\n%s", err, compiled.TOML, out)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("expected non-empty dry-run output for %s", tc.name)
			}
			if !strings.Contains(out, "Summary") {
				t.Fatalf("expected dry-run Summary output for %s:\n%s", tc.name, out)
			}
		})
	}
}
