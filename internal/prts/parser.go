package prts

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

var (
	shanghai = func() *time.Location {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			return time.FixedZone("CST", 8*3600)
		}
		return loc
	}()
	rawDateRE     = regexp.MustCompile(`^1/(20[0-9]{2})/([0-9]{1,2})/([0-9]{1,2})(?:/|$)`)
	dateRE        = regexp.MustCompile(`(20\d\d)[年./-](\d{1,2})[月./-](\d{1,2})日?`)
	rowRE         = regexp.MustCompile(`(?i)</tr>|</li>|<hr[^>]*>|\n\|-\s*|\}\}\s*\n`)
	tags          = regexp.MustCompile(`<[^>]*>`)
	titleRE       = regexp.MustCompile(`(?:title="|\[\[|(?:活动名称|名称|title)\s*=\s*)([^"\]|<>\n]{1,120})`)
	stageLinkRE   = regexp.MustCompile(`\{\{关卡链接\|([A-Za-z0-9-]+)\}\}`)
	normalStageRE = regexp.MustCompile(`^([A-Z]{2,4})-(\d+)$`)
	stageRewardRE = regexp.MustCompile(`\{\{关卡报酬\|([^|}]+)(?:\|([^}]*))?\}\}`)
	rewardCountRE = regexp.MustCompile(`(?:^|\|)n=\d+`)
)

func dateParts(parts []string) string {
	m, _ := strconv.Atoi(parts[2])
	d, _ := strconv.Atoi(parts[3])
	day := fmt.Sprintf("%s-%02d-%02d", parts[1], m, d)
	if _, err := time.Parse(time.DateOnly, day); err != nil {
		return ""
	}
	return day
}

func classify(s string) (string, string) {
	for _, c := range []struct{ keyword, category, color string }{
		{"复刻", "rerun", "emerald"}, {"危机合约", "cc", "rose"}, {"寻访", "banner", "violet"},
		{"故事集", "vignette", "amber"}, {"支线故事", "sidestory", "blue"}, {"SideStory", "sidestory", "blue"},
		{"限时活动", "sidestory", "blue"}, {"集成战略", "sidestory", "violet"}, {"维护", "maintenance", "slate"},
	} {
		if strings.Contains(s, c.keyword) {
			return c.category, c.color
		}
	}
	return "other", "slate"
}

type askResult struct {
	FullURL   string
	Printouts map[string][]json.RawMessage
}

func askDate(values []json.RawMessage) string {
	for _, value := range values {
		var date struct{ Timestamp, Raw string }
		if json.Unmarshal(value, &date) != nil {
			continue
		}
		if ts, err := strconv.ParseInt(date.Timestamp, 10, 64); err == nil && ts > 0 {
			return time.Unix(ts, 0).In(shanghai).Format(time.DateOnly)
		}
		if parts := rawDateRE.FindStringSubmatch(date.Raw); parts != nil {
			if day := dateParts(parts); day != "" {
				return day
			}
		}
	}
	return ""
}

func (r askResult) event(key string) domain.PRTSEvent {
	title := key
	for _, raw := range r.Printouts["名称"] {
		var name string
		if json.Unmarshal(raw, &name) == nil && strings.TrimSpace(name) != "" {
			title = strings.TrimSpace(name)
			break
		}
	}
	labels := []string{title}
	for _, raw := range r.Printouts["分类"] {
		var category struct{ FullText string }
		if json.Unmarshal(raw, &category) == nil {
			labels = append(labels, category.FullText)
		}
	}
	cat, color := classify(strings.Join(labels, " "))
	link := r.FullURL
	if strings.HasPrefix(link, "//") {
		link = "https:" + link
	} else if !strings.HasPrefix(link, "https://") {
		link = "https://prts.wiki/w/" + url.PathEscape(key)
	}
	return domain.PRTSEvent{Title: title, Category: cat, Color: color, URL: link,
		StartDate: askDate(r.Printouts["活动开始时间"]), EndDate: askDate(r.Printouts["活动结束时间"])}
}

// Parse accepts Semantic MediaWiki ask results and legacy parse responses.
func Parse(data []byte) ([]domain.PRTSEvent, error) {
	var page struct {
		Query struct{ Results map[string]askResult }
		Parse struct{ Text, Wikitext any }
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, err
	}
	var events []domain.PRTSEvent
	seen := map[string]bool{}
	add := func(e domain.PRTSEvent) {
		if e.Title == "" || len(e.Title) > 360 || e.StartDate == "" || e.EndDate < e.StartDate {
			return
		}
		e.ID = fmt.Sprintf("prts-%.16x", sha256.Sum256([]byte(e.Title+e.StartDate)))
		if !seen[e.ID] {
			seen[e.ID] = true
			events = append(events, e)
		}
	}
	// Stable keys also decide which URL wins for duplicate titles and dates.
	for _, key := range slices.Sorted(maps.Keys(page.Query.Results)) {
		add(page.Query.Results[key].event(key))
	}
	if len(events) > 0 {
		slices.SortStableFunc(events, func(a, b domain.PRTSEvent) int { return cmp.Compare(a.StartDate, b.StartDate) })
		return events, nil
	}
	// MediaWiki formatversion=2 uses strings. Older versions wrap text in {"*":...}.
	for _, raw := range []any{page.Parse.Text, page.Parse.Wikitext} {
		if obj, ok := raw.(map[string]any); ok {
			raw = obj["*"]
		}
		text, _ := raw.(string)
		for _, row := range rowRE.Split(html.UnescapeString(text), -1) {
			dates := dateRE.FindAllStringSubmatch(row, 2)
			if len(dates) != 2 {
				continue
			}
			start, end := dateParts(dates[0]), dateParts(dates[1])
			if start == "" || end < start {
				continue
			}
			title := ""
			for _, m := range titleRE.FindAllStringSubmatch(row, -1) {
				if !strings.HasPrefix(m[1], "文件:") && !strings.HasPrefix(m[1], "File:") {
					title = strings.TrimSpace(m[1])
					break
				}
			}
			if title == "" {
				title = strings.TrimSpace(strings.Split(tags.ReplaceAllString(row, " "), dates[0][0])[0])
			}
			cat, color := classify(row)
			add(domain.PRTSEvent{Title: title, Category: cat, Color: color, StartDate: start, EndDate: end, URL: "https://prts.wiki/w/" + url.PathEscape(title)})
		}
		if len(events) > 0 {
			break
		}
	}
	if len(events) == 0 {
		return nil, errors.New("PRTS 未返回可解析活动")
	}
	return events, nil
}

// IsSideStory reports whether a PRTS event is a short-term SideStory activity
// (including reruns), explicitly excluding permanent modes such as 集成战略.
func IsSideStory(e domain.PRTSEvent) bool {
	if strings.Contains(e.Title, "集成战略") {
		return false
	}
	lower := strings.ToLower(e.Title)
	return strings.EqualFold(e.Category, "sidestory") || strings.Contains(lower, "sidestory") || strings.Contains(e.Title, "支线故事")
}

// ParseSideStoryDrops extracts the top 3 high-efficiency material stages (e.g.
// UR-8 / UR-7 / UR-6) in descending stage order, plus any normal activity stage
// whose regular drops contain the exact material names "固源岩" or "装置".
func ParseSideStoryDrops(wikitext string) []domain.PRTSStageDrop {
	if wikitext == "" {
		return nil
	}
	if idx := strings.Index(wikitext, "==关卡信息=="); idx >= 0 {
		wikitext = wikitext[idx:]
	}
	type parsedStage struct {
		code    string
		num     int
		primary string
		special string
	}
	var stages []parsedStage
	seen := map[string]bool{}

	lines := strings.Split(wikitext, "\n")
	for i := 0; i < len(lines); i++ {
		m := stageLinkRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		code := strings.TrimSpace(m[1])
		sm := normalStageRE.FindStringSubmatch(code)
		if sm == nil || seen[code] {
			continue
		}
		num, err := strconv.Atoi(sm[2])
		if err != nil || num <= 0 {
			continue
		}
		// Collect cell lines belonging to this stage row until the next row delimiter or section.
		var cells []string
		for j := i + 1; j < len(lines); j++ {
			trimmed := strings.TrimSpace(lines[j])
			if strings.HasPrefix(trimmed, "|-") || strings.HasPrefix(trimmed, "|}") || strings.HasPrefix(trimmed, "==") || stageLinkRE.MatchString(trimmed) {
				break
			}
			if strings.HasPrefix(trimmed, "|") && !strings.HasPrefix(trimmed, "|-") {
				cells = append(cells, trimmed)
			}
		}
		if len(cells) == 0 {
			continue
		}
		// Find the regular drop cell (contains {{关卡报酬|...}} without 三星获得).
		regularCell := ""
		for j := len(cells) - 1; j >= 0; j-- {
			if strings.Contains(cells[j], "{{关卡报酬|") && !strings.Contains(cells[j], "三星获得") {
				regularCell = cells[j]
				break
			}
		}
		if regularCell == "" {
			continue
		}
		var materials []string
		var special string
		for _, rm := range stageRewardRE.FindAllStringSubmatch(regularCell, -1) {
			item := strings.TrimSpace(rm[1])
			rest := ""
			if len(rm) > 2 {
				rest = rm[2]
			}
			// Skip event currency (has |n=<count> or empty rate in first param) and originite.
			if item == "" || item == "至纯源石" || rewardCountRE.MatchString(rest) {
				continue
			}
			rate := ""
			if rest != "" {
				rate = strings.TrimSpace(strings.SplitN(rest, "|", 2)[0])
			}
			if rate == "" || rate == "三星获得" {
				continue
			}
			materials = append(materials, item)
			// Strictly exact match only: "固源岩" or "装置" (never 源岩 / 固源岩组 / 破损装置 / 全新装置).
			if special == "" && (item == "固源岩" || item == "装置") {
				special = item
			}
		}
		if len(materials) == 0 {
			continue
		}
		seen[code] = true
		stages = append(stages, parsedStage{
			code:    code,
			num:     num,
			primary: materials[0],
			special: special,
		})
	}
	if len(stages) == 0 {
		return nil
	}
	// Sort descending by stage number (e.g., UR-8, UR-7, UR-6, UR-5, UR-4...).
	slices.SortStableFunc(stages, func(a, b parsedStage) int {
		if a.num != b.num {
			return cmp.Compare(b.num, a.num)
		}
		return cmp.Compare(a.code, b.code)
	})
	var out []domain.PRTSStageDrop
	for idx, st := range stages {
		if idx < 3 {
			mat := st.primary
			if st.special != "" {
				mat = st.special
			}
			out = append(out, domain.PRTSStageDrop{Stage: st.code, Material: mat, Special: st.special})
			continue
		}
		if st.special != "" {
			out = append(out, domain.PRTSStageDrop{Stage: st.code, Material: st.special, Special: st.special})
		}
	}
	return out
}
