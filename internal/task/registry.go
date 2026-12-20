package task

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/schemas"
)

type schemaIndex struct {
	SchemaVersion int      `json:"schemaVersion"`
	Steps         []string `json:"steps"`
}

// Registry holds embedded declarative StepDefinitions loaded from schemas/tasks/*.json.
type Registry struct {
	schemaVersion int
	ordered       []domain.StepDefinition
	byID          map[string]domain.StepDefinition
}

func LoadRegistry() (*Registry, error) {
	idxBytes, err := schemas.TaskSchemas.ReadFile("tasks/index.json")
	if err != nil {
		return nil, fmt.Errorf("read schemas/tasks/index.json: %w", err)
	}
	var idx schemaIndex
	if err := json.Unmarshal(idxBytes, &idx); err != nil {
		return nil, fmt.Errorf("parse schemas/tasks/index.json: %w", err)
	}

	reg := &Registry{
		schemaVersion: idx.SchemaVersion,
		ordered:       make([]domain.StepDefinition, 0, len(idx.Steps)),
		byID:          make(map[string]domain.StepDefinition, len(idx.Steps)),
	}
	for _, stepID := range idx.Steps {
		raw, err := schemas.TaskSchemas.ReadFile("tasks/" + stepID + ".json")
		if err != nil {
			return nil, fmt.Errorf("read task schema %s: %w", stepID, err)
		}
		var def domain.StepDefinition
		if err := json.Unmarshal(raw, &def); err != nil {
			return nil, fmt.Errorf("parse task schema %s: %w", stepID, err)
		}
		if def.ID != stepID {
			return nil, fmt.Errorf("schema id mismatch: file %s declares %s", stepID, def.ID)
		}
		reg.ordered = append(reg.ordered, def)
		reg.byID[def.ID] = def
	}
	return reg, nil
}

func (r *Registry) SchemaVersion() int {
	return r.schemaVersion
}

func (r *Registry) List() []domain.StepDefinition {
	out := make([]domain.StepDefinition, len(r.ordered))
	copy(out, r.ordered)
	return out
}

func (r *Registry) Get(id string) (domain.StepDefinition, bool) {
	def, ok := r.byID[id]
	return def, ok
}

// ValidateVisualPayload validates all StepInstances against their declarative StepDefinitions
// and normalizes missing fields to schema defaults.
func (r *Registry) ValidateVisualPayload(payload *domain.VisualTaskPayload) error {
	if payload == nil {
		return fmt.Errorf("visual payload is required")
	}
	if payload.SchemaVersion == 0 {
		payload.SchemaVersion = r.schemaVersion
	}
	if payload.PostAction == "" {
		payload.PostAction = domain.PostRelease
	}
	switch payload.PostAction {
	case domain.PostRelease, domain.PostCloseGame, domain.PostKeepAlive:
	default:
		return fmt.Errorf("invalid postAction: %q", payload.PostAction)
	}
	if len(payload.Steps) == 0 {
		return fmt.Errorf("visual task must contain at least one step")
	}

	seenIDs := make(map[string]struct{}, len(payload.Steps))
	for i := range payload.Steps {
		st := &payload.Steps[i]
		if st.ID == "" {
			return fmt.Errorf("step[%d]: id is required", i)
		}
		if _, dup := seenIDs[st.ID]; dup {
			return fmt.Errorf("step[%d]: duplicate step instance id %q", i, st.ID)
		}
		seenIDs[st.ID] = struct{}{}

		def, ok := r.Get(st.DefinitionID)
		if !ok {
			return fmt.Errorf("step[%d]: unknown step definition %q", i, st.DefinitionID)
		}
		if st.DefinitionVersion == 0 {
			st.DefinitionVersion = def.Version
		}
		if st.Label == "" {
			st.Label = def.Label
		}
		if st.Params == nil {
			st.Params = map[string]any{}
		}
		if err := validateStepParams(def, st.Params); err != nil {
			return fmt.Errorf("step[%d] (%s): %w", i, def.ID, err)
		}
	}
	return nil
}

func validateStepParams(def domain.StepDefinition, params map[string]any) error {
	allowed := make(map[string]domain.FieldSchema, len(def.Fields))
	for _, f := range def.Fields {
		allowed[f.Key] = f
	}
	// Gracefully strip deprecated per-step server/client_type from legacy saved tasks
	// when the target step schema does not declare them.
	if _, ok := allowed["server"]; !ok {
		delete(params, "server")
	}
	if _, ok := allowed["client_type"]; !ok {
		delete(params, "client_type")
	}
	for _, f := range def.Fields {
		val, exists := params[f.Key]
		if !exists || val == nil {
			val = cloneDefault(f.Default)
			if val == nil {
				params[f.Key] = nil
				continue
			}
		}
		coerced, err := validateFieldValue(f, val)
		if err != nil {
			return fmt.Errorf("field %q: %w", f.Key, err)
		}
		params[f.Key] = coerced
	}
	// Reject unknown keys in strict visual mode to keep compiled TOML deterministic.
	var unknown []string
	for k := range params {
		if _, ok := allowed[k]; !ok {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return fmt.Errorf("unknown field(s): %v", unknown)
	}
	return nil
}

// FieldVisible reports whether a conditional field's visibleWhen predicates match params.
func FieldVisible(f domain.FieldSchema, params map[string]any) bool {
	if len(f.VisibleWhen) == 0 {
		return true
	}
	for depKey, expectedVals := range f.VisibleWhen {
		actual := params[depKey]
		matched := false
		for _, exp := range expectedVals {
			if valueMatchesCondition(actual, exp) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func valueMatchesCondition(actual, expected any) bool {
	if ab, ok := actual.(bool); ok {
		eb, eok := expected.(bool)
		return eok && ab == eb
	}
	if an, err := toInt64(actual); err == nil {
		if en, eerr := toInt64(expected); eerr == nil {
			return an == en
		}
	}
	if as, ok := actual.(string); ok {
		es, eok := expected.(string)
		return eok && as == es
	}
	return actual == expected
}

func validateFieldValue(f domain.FieldSchema, val any) (any, error) {
	switch f.Type {
	case "boolean":
		b, ok := val.(bool)
		if !ok {
			return nil, fmt.Errorf("expected boolean")
		}
		return b, nil
	case "integer":
		n, err := toInt64(val)
		if err != nil {
			return nil, err
		}
		if f.Min != nil && float64(n) < *f.Min {
			return nil, fmt.Errorf("must be >= %v", *f.Min)
		}
		if f.Max != nil && float64(n) > *f.Max {
			return nil, fmt.Errorf("must be <= %v", *f.Max)
		}
		return n, nil
	case "number", "slider":
		n, err := toFloat64(val)
		if err != nil {
			return nil, err
		}
		if f.Min != nil && n < *f.Min {
			return nil, fmt.Errorf("must be >= %v", *f.Min)
		}
		if f.Max != nil && n > *f.Max {
			return nil, fmt.Errorf("must be <= %v", *f.Max)
		}
		return n, nil
	case "string":
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("expected string")
		}
		return s, nil
	case "select":
		if f.ValueType == "integer" {
			n, err := toInt64(val)
			if err != nil {
				return nil, err
			}
			if !optionMatches(f.Options, n) {
				return nil, fmt.Errorf("invalid option %v", n)
			}
			return n, nil
		}
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("expected string option")
		}
		if !optionMatches(f.Options, s) {
			return nil, fmt.Errorf("invalid option %q", s)
		}
		return s, nil
	case "multiselect":
		rawSlice, err := toAnySlice(val)
		if err != nil {
			return nil, err
		}
		if f.ItemType == "integer" {
			out := make([]int64, 0, len(rawSlice))
			for _, item := range rawSlice {
				n, err := toInt64(item)
				if err != nil {
					return nil, err
				}
				if !optionMatches(f.Options, n) {
					return nil, fmt.Errorf("invalid option %v", n)
				}
				out = append(out, n)
			}
			return out, nil
		}
		out := make([]string, 0, len(rawSlice))
		for _, item := range rawSlice {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("expected string array item")
			}
			if !optionMatches(f.Options, s) {
				return nil, fmt.Errorf("invalid option %q", s)
			}
			out = append(out, s)
		}
		return out, nil
	case "tags":
		rawSlice, err := toAnySlice(val)
		if err != nil {
			return nil, err
		}
		out := make([]string, 0, len(rawSlice))
		for _, item := range rawSlice {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("expected string tag")
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return val, nil
	}
}

func optionMatches(opts []domain.OptionSchema, candidate any) bool {
	if len(opts) == 0 {
		return true
	}
	for _, opt := range opts {
		switch cv := candidate.(type) {
		case int64:
			if ov, err := toInt64(opt.Value); err == nil && ov == cv {
				return true
			}
		case string:
			if ov, ok := opt.Value.(string); ok && ov == cv {
				return true
			}
		}
	}
	return false
}

func toInt64(v any) (int64, error) {
	switch n := v.(type) {
	case int:
		return int64(n), nil
	case int64:
		return n, nil
	case float64:
		if math.Trunc(n) != n {
			return 0, fmt.Errorf("expected integer, got %v", n)
		}
		return int64(n), nil
	case json.Number:
		return n.Int64()
	default:
		return 0, fmt.Errorf("expected integer")
	}
}

func toFloat64(v any) (float64, error) {
	switch n := v.(type) {
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case float64:
		return n, nil
	case json.Number:
		return n.Float64()
	default:
		return 0, fmt.Errorf("expected number")
	}
}

func toAnySlice(v any) ([]any, error) {
	switch s := v.(type) {
	case []any:
		return s, nil
	case []string:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, nil
	case []int:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, nil
	case []int64:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected array")
	}
}

func cloneDefault(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// DefaultBilibiliDailyPayload mirrors the standard 8-step bili_daily.toml.
func DefaultBilibiliDailyPayload() *domain.VisualTaskPayload {
	return &domain.VisualTaskPayload{
		SchemaVersion: 1,
		Description:   "国服 B 服标准日常一键长草",
		PostAction:    domain.PostRelease,
		Steps: []domain.StepInstance{
			{
				ID: "step-startup", DefinitionID: "StartUp", DefinitionVersion: 1,
				Label: "开始唤醒", Enabled: true,
				Params: map[string]any{"client_type": "Bilibili", "start_game_enabled": true},
			},
			{
				ID: "step-award-open", DefinitionID: "Award", DefinitionVersion: 1,
				Label: "开局领邮件与福利", Enabled: true,
				Params: map[string]any{"award": false, "mail": true, "recruit": true, "orundum": true, "mining": true, "specialaccess": false},
			},
			{
				ID: "step-recruit", DefinitionID: "Recruit", DefinitionVersion: 1,
				Label: "自动公招", Enabled: true,
				Params: map[string]any{"refresh": true, "select": []int64{4, 5}, "confirm": []int64{3, 4}, "times": int64(4), "set_time": true, "expedite": false, "skip_robot": true},
			},
			{
				ID: "step-infrast", DefinitionID: "Infrast", DefinitionVersion: 1,
				Label: "基建换班", Enabled: true,
				Params: map[string]any{
					"mode": int64(0), "facility": []string{"Mfg", "Trade", "Power", "Control", "Reception", "Office", "Dorm"},
					"drones": "Money", "threshold": 0.3, "replenish": true,
					"dorm_notstationed_enabled": true, "dorm_trust_enabled": true,
					"reception_message_board": true, "reception_clue_exchange": true, "reception_send_clue": true,
				},
			},
			{
				ID: "step-mall", DefinitionID: "Mall", DefinitionVersion: 1,
				Label: "信用收支", Enabled: true,
				Params: map[string]any{
					"visit_friends": true, "shopping": true,
					"buy_first": []string{"招聘许可", "龙门币"}, "blacklist": []string{"加急许可", "家具零件", "碳"},
					"force_shopping_if_credit_full": true, "only_buy_discount": false, "reserve_max_credit": false, "credit_fight": false,
				},
			},
			{
				ID: "step-fight", DefinitionID: "Fight", DefinitionVersion: 1,
				Label: "理智作战", Enabled: true,
				Params: map[string]any{
					"stage": "", "medicine": int64(0), "expiring_medicine": int64(99),
					"stone": int64(0), "times": int64(0), "series": int64(0),
				},
			},
			{
				ID: "step-award-end", DefinitionID: "Award", DefinitionVersion: 1,
				Label: "领取日常与周常奖励", Enabled: true,
				Params: map[string]any{"award": true, "mail": true, "recruit": false, "orundum": false, "mining": false, "specialaccess": false},
			},
			{
				ID: "step-closedown", DefinitionID: "CloseDown", DefinitionVersion: 1,
				Label: "关闭游戏", Enabled: true,
				Params: map[string]any{},
			},
		},
	}
}
