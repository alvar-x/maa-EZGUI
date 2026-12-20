package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/maa"
)

type recruitOperator struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Rarity int      `json:"rarity"`
	Tags   []string `json:"tags"`
}
type extensionCatalog struct {
	Professions map[string]string `json:"professions"`
	SortIndex   map[string]int    `json:"sortIndex"`
	Sim         bool              `json:"sim"`
	Operators   []recruitOperator `json:"operators"`
	Items       map[string]string `json:"items"`
	Games       map[string]string `json:"games"`
}

func readCatalog(dir string) extensionCatalog {
	c := extensionCatalog{
		Operators: []recruitOperator{}, Items: map[string]string{}, Games: map[string]string{},
		Professions: map[string]string{}, SortIndex: map[string]int{},
	}
	read := func(path string, dst any) bool {
		b, err := os.ReadFile(filepath.Join(dir, path))
		return err == nil && json.Unmarshal(b, dst) == nil
	}
	var pool struct{ Operators []recruitOperator }
	if read("recruitment.json", &pool) && len(pool.Operators) > 0 {
		c.Operators = pool.Operators
	}
	var battle struct {
		Chars map[string]struct {
			Profession string
			SortIndex  *int
		}
	}
	if read("battle_data.json", &battle) {
		for id, char := range battle.Chars {
			if char.Profession != "" {
				c.Professions[id] = char.Profession
			}
			if char.SortIndex != nil {
				c.SortIndex[id] = *char.SortIndex
			}
		}
	}
	var items map[string]struct{ Name string }
	if read("item_index.json", &items) {
		for id, item := range items {
			c.Items[id] = item.Name
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "tasks/MiniGame"))
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		var tasks map[string]json.RawMessage
		if !read(filepath.Join("tasks/MiniGame", entry.Name()), &tasks) {
			continue
		}
		for key, raw := range tasks {
			if strings.HasPrefix(key, "MiniGame@") && strings.HasSuffix(key, "@Begin") {
				var task struct{ Doc string }
				_ = json.Unmarshal(raw, &task)
				c.Games[key] = task.Doc
			}
		}
	}
	return c
}

func (s *Server) resourceDir(r *http.Request) (string, error) {
	if cli, ok := s.cfg.Executor.(*maa.CLIExecutor); ok {
		return cli.ResourceDir(r.Context())
	}
	return filepath.Join(maa.DefaultDataDir(), "resource"), nil
}

func (s *Server) handleExtensionCatalog(w http.ResponseWriter, r *http.Request) {
	dir, err := s.resourceDir(r)
	if err != nil {
		writeError(w, 503, errors.New("无法定位当前 MAA 资源包"))
		return
	}
	c := readCatalog(dir)
	c.Sim = s.cfg.SimMode
	writeJSON(w, 200, c)
}

var codePattern = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)

func (s *Server) handleCopilot(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !codePattern.MatchString(code) {
		writeError(w, 400, errors.New("请输入数字作业编号"))
		return
	}
	req, _ := http.NewRequestWithContext(r.Context(), "GET", "https://prts.maa.plus/copilot/get/"+code, nil)
	client := http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		writeError(w, 502, errors.New("作业站连接失败，可直接导入 JSON"))
		return
	}
	defer resp.Body.Close()
	var result struct {
		Status int `json:"status_code"`
		Data   struct{ Content string }
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 5<<20)).Decode(&result) != nil || result.Status != 200 || !json.Valid([]byte(result.Data.Content)) {
		writeError(w, 502, errors.New("作业不存在或作业站返回无效数据"))
		return
	}
	writeJSON(w, 200, json.RawMessage(result.Data.Content))
}

type recognition struct {
	Sim             bool              `json:"sim"`
	Depot           map[string]int    `json:"depot,omitempty"`
	ExactCurrencies []string          `json:"exactCurrencies,omitempty"`
	Operators       []json.RawMessage `json:"operators,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
}

func (out *recognition) parse(reader io.Reader) {
	log := maa.ParseRecognition(reader)
	if log.Depot != nil {
		out.Depot = log.Depot
	}
	if log.Operators != nil {
		out.Operators = log.Operators
	}
	if log.Tags != nil {
		out.Tags = log.Tags
	}
}

func (out *recognition) mergeHUD(r io.Reader) {
	const limit = 1024
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	var hud map[string]*int
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &hud) != nil {
		return
	}
	for _, id := range []string{"4001", "4003", "4002"} {
		if hud[id] == nil {
			continue
		}
		value := *hud[id]
		if !maa.HUDConsistent(out.Depot, id, value) {
			continue
		}
		out.Depot[id] = value
		out.ExactCurrencies = append(out.ExactCurrencies, id)
	}
	// Permit counts come from the All tab. MaaCore omits these IDs.
	for _, id := range []string{"7003", "7004"} {
		if n := hud[id]; n != nil && *n >= 0 && *n <= 999999999 {
			out.Depot[id] = *n
		}
	}
}

func (s *Server) handleRecognition(w http.ResponseWriter, r *http.Request) {
	att, err := s.cfg.Store.GetLatestAttemptByRun(r.Context(), r.PathValue("runId"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	result := recognition{Sim: att.BundleID == "sim" || s.cfg.SimMode}
	if !result.Sim && filepath.IsLocal(att.ID) && filepath.Base(att.ID) == att.ID && att.ID != "." {
		dir := filepath.Join(s.cfg.AttemptsDir, att.ID)
		for _, name := range []string{"stdout.log", "stderr.log"} {
			if f := s.artifact(dir, name); f != nil {
				result.parse(f)
				f.Close()
			}
		}
		if result.Depot != nil {
			if f := s.artifact(dir, maa.HUDArtifact); f != nil {
				result.mergeHUD(f)
				f.Close()
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}
