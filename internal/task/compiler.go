package task

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/pelletier/go-toml/v2"
)

type maaTaskBlock struct {
	Name   string         `toml:"name"`
	Type   string         `toml:"type"`
	Params map[string]any `toml:"params,omitempty"`
}

type maaTOMLDoc struct {
	Tasks []maaTaskBlock `toml:"tasks"`
}

// Compiler compiles RunSnapshots / VisualTaskPayloads into deterministic ephemeral maa-cli TOML
// plus an ordinal sidecar for live step progress tracking.
type Compiler struct {
	reg *Registry
}

func NewCompiler(reg *Registry) *Compiler {
	return &Compiler{reg: reg}
}

func (c *Compiler) CompileSnapshot(snap domain.RunSnapshot) (domain.CompiledTask, error) {
	if snap.Mode == domain.TaskModeSource {
		if strings.TrimSpace(snap.RawTOML) == "" {
			return domain.CompiledTask{}, fmt.Errorf("source task has empty TOML content")
		}
		steps := parseSidecarFromRawTOML(snap.RawTOML)
		return domain.CompiledTask{
			TOML:           snap.RawTOML,
			Steps:          steps,
			PostAction:     domain.PostRelease,
			NeedsGameStart: true,
			RawSource:      true,
		}, nil
	}
	if snap.Visual == nil {
		return domain.CompiledTask{}, fmt.Errorf("visual snapshot missing payload")
	}
	return c.CompileVisual(*snap.Visual)
}

func (c *Compiler) CompileVisual(payload domain.VisualTaskPayload) (domain.CompiledTask, error) {
	// Shallow copy to normalize without mutating caller unexpectedly
	cp := payload
	cp.Steps = make([]domain.StepInstance, len(payload.Steps))
	for i, st := range payload.Steps {
		pm := make(map[string]any, len(st.Params))
		for k, v := range st.Params {
			pm[k] = v
		}
		st.Params = pm
		cp.Steps[i] = st
	}
	if err := c.reg.ValidateVisualPayload(&cp); err != nil {
		return domain.CompiledTask{}, err
	}

	var blocks []maaTaskBlock
	var sidecar []domain.CompiledStep
	needsGameStart := false
	hasCloseDown := false
	clientType := "Bilibili"

	for _, st := range cp.Steps {
		if !st.Enabled {
			continue
		}
		def, ok := c.reg.Get(st.DefinitionID)
		if !ok {
			return domain.CompiledTask{}, fmt.Errorf("unknown step definition %q", st.DefinitionID)
		}
		if def.Executor != "maa" {
			continue
		}

		params := make(map[string]any, len(st.Params)+len(def.FixedParams))
		for _, f := range def.Fields {
			if !FieldVisible(f, st.Params) {
				continue
			}
			val, exists := st.Params[f.Key]
			if !exists {
				continue
			}
			if f.OmitIfZero && isZeroNumber(val) {
				continue
			}
			if f.OmitIfEmpty && isEmptyValue(val) {
				continue
			}
			if f.BoolMap {
				bm := toBoolMap(val)
				if len(bm) == 0 && f.OmitIfEmpty {
					continue
				}
				params[f.Key] = bm
				continue
			}
			params[f.Key] = normalizeTOMLValue(val)
		}
		for k, v := range def.FixedParams {
			params[k] = normalizeTOMLValue(v)
		}
		if ct, ok := params["client_type"].(string); ok && ct != "" {
			clientType = ct
		}
		if def.MAAType == "StartUp" {
			needsGameStart = true
		}
		if def.MAAType == "CloseDown" {
			hasCloseDown = true
			if ct, _ := params["client_type"].(string); ct == "" {
				params["client_type"] = clientType
			}
		}

		ordinal := len(sidecar) + 1
		displayName := st.Label
		if displayName == "" {
			displayName = def.Label
		}
		blocks = append(blocks, maaTaskBlock{
			Name:   fmt.Sprintf("%02d %s", ordinal, displayName),
			Type:   def.MAAType,
			Params: params,
		})
		sidecar = append(sidecar, domain.CompiledStep{
			Ordinal:        ordinal,
			StepInstanceID: st.ID,
			DefinitionID:   def.ID,
			MAAType:        def.MAAType,
			DisplayName:    displayName,
		})
	}

	if len(blocks) == 0 {
		return domain.CompiledTask{}, fmt.Errorf("no enabled MAA steps to execute")
	}

	// If user selected postAction == close_game and didn't explicitly include CloseDown, append it cleanly.
	if cp.PostAction == domain.PostCloseGame && !hasCloseDown {
		ordinal := len(sidecar) + 1
		blocks = append(blocks, maaTaskBlock{
			Name:   fmt.Sprintf("%02d 关闭游戏", ordinal),
			Type:   "CloseDown",
			Params: map[string]any{"client_type": clientType},
		})
		sidecar = append(sidecar, domain.CompiledStep{
			Ordinal:        ordinal,
			StepInstanceID: "auto-closedown",
			DefinitionID:   "CloseDown",
			MAAType:        "CloseDown",
			DisplayName:    "关闭游戏",
		})
	}

	var buf bytes.Buffer
	buf.WriteString("# Auto-generated ephemeral task by maa-EZGUI\n\n")
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(maaTOMLDoc{Tasks: blocks}); err != nil {
		return domain.CompiledTask{}, fmt.Errorf("encode compiled TOML: %w", err)
	}

	return domain.CompiledTask{
		TOML:           buf.String(),
		Steps:          sidecar,
		PostAction:     cp.PostAction,
		NeedsGameStart: needsGameStart,
		RawSource:      false,
	}, nil
}

// ParseRawTOMLToVisual converts a standard maa-cli TOML file into a visual payload copy
// without modifying the original raw source task.
func (c *Compiler) ParseRawTOMLToVisual(rawTOML string) (*domain.VisualTaskPayload, error) {
	var doc maaTOMLDoc
	if err := toml.Unmarshal([]byte(rawTOML), &doc); err != nil {
		return nil, fmt.Errorf("parse TOML: %w", err)
	}
	if len(doc.Tasks) == 0 {
		return nil, fmt.Errorf("TOML contains no [[tasks]] entries")
	}
	payload := &domain.VisualTaskPayload{
		SchemaVersion: c.reg.SchemaVersion(),
		PostAction:    domain.PostRelease,
		Steps:         make([]domain.StepInstance, 0, len(doc.Tasks)),
	}
	for i, blk := range doc.Tasks {
		def, ok := c.reg.Get(blk.Type)
		if !ok {
			return nil, fmt.Errorf("unsupported task type %q in visual converter (keep in source mode)", blk.Type)
		}
		params := make(map[string]any)
		for _, f := range def.Fields {
			if v, exists := blk.Params[f.Key]; exists {
				if f.BoolMap {
					params[f.Key] = fromBoolMap(v)
				} else {
					params[f.Key] = v
				}
			} else {
				params[f.Key] = cloneDefault(f.Default)
			}
		}
		label := blk.Name
		if label == "" {
			label = def.Label
		}
		payload.Steps = append(payload.Steps, domain.StepInstance{
			ID:                fmt.Sprintf("step-%02d-%s", i+1, strings.ToLower(def.ID)),
			DefinitionID:      def.ID,
			DefinitionVersion: def.Version,
			Label:             label,
			Enabled:           true,
			Params:            params,
		})
	}
	if err := c.reg.ValidateVisualPayload(payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func parseSidecarFromRawTOML(rawTOML string) []domain.CompiledStep {
	var doc maaTOMLDoc
	if err := toml.Unmarshal([]byte(rawTOML), &doc); err != nil {
		return nil
	}
	out := make([]domain.CompiledStep, 0, len(doc.Tasks))
	for i, blk := range doc.Tasks {
		name := blk.Name
		if name == "" {
			name = blk.Type
		}
		out = append(out, domain.CompiledStep{
			Ordinal:        i + 1,
			StepInstanceID: fmt.Sprintf("raw-%02d", i+1),
			DefinitionID:   blk.Type,
			MAAType:        blk.Type,
			DisplayName:    name,
		})
	}
	return out
}

func isZeroNumber(v any) bool {
	switch n := v.(type) {
	case int:
		return n == 0
	case int64:
		return n == 0
	case float64:
		return n == 0
	default:
		return false
	}
}

func isEmptyValue(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) == ""
	case []string:
		return len(x) == 0
	case []int64:
		return len(x) == 0
	case []any:
		return len(x) == 0
	case map[string]bool:
		return len(x) == 0
	default:
		return false
	}
}

func toBoolMap(v any) map[string]bool {
	out := map[string]bool{}
	switch x := v.(type) {
	case []string:
		for _, k := range x {
			if k != "" {
				out[k] = true
			}
		}
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && s != "" {
				out[s] = true
			}
		}
	}
	return out
}

func fromBoolMap(v any) []string {
	out := []string{}
	switch m := v.(type) {
	case map[string]any:
		for k, val := range m {
			if b, ok := val.(bool); ok && b {
				out = append(out, k)
			}
		}
	case map[string]bool:
		for k, b := range m {
			if b {
				out = append(out, k)
			}
		}
	}
	return out
}

func normalizeTOMLValue(v any) any {
	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			return []string{}
		}
		allInt := true
		ints := make([]int64, 0, len(x))
		for _, it := range x {
			if n, err := toInt64(it); err == nil {
				ints = append(ints, n)
			} else {
				allInt = false
				break
			}
		}
		if allInt {
			return ints
		}
		allStr := true
		strs := make([]string, 0, len(x))
		for _, it := range x {
			if s, ok := it.(string); ok {
				strs = append(strs, s)
			} else {
				allStr = false
				break
			}
		}
		if allStr {
			return strs
		}
		return x
	default:
		return v
	}
}
