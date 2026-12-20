package prts

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCacheAndFallback(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	now := time.Date(2026, 12, 15, 17, 0, 0, 0, time.UTC)
	calls := 0
	c := Client{Store: st, transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "prts.wiki" || r.Method != "GET" {
			t.Fatal(r.URL)
		}
		q := r.URL.Query()
		cutoff := time.Now().In(shanghai).AddDate(0, 0, -30).Format(time.DateOnly)
		if q.Get("action") != "ask" || q.Get("format") != "json" || q.Get("query") != "[[分类:有活动信息的页面]][[活动结束时间::>>"+cutoff+"]]|?分类|?名称|?活动开始时间|?活动结束时间|sort=活动开始时间|order=desc|limit=40" {
			t.Fatal(q)
		}
		if calls > 1 {
			return nil, errors.New("offline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"parse":{"text":"<tr><td><a title=\"复刻\">复刻</a></td><td>2026年12月16日 - 2026年12月21日</td></tr><tr>限时寻访 2026/12/30 ~ 2027/01/05</tr>"}}`))}, nil
	})}
	ctx := t.Context()
	if got := c.Events(ctx, now, 3, false, true); got.Source != "fallback" || !got.Stale || len(got.Events) == 0 {
		t.Fatal(got)
	}
	if got := c.Events(ctx, now, 3, false, false); got.Source != "live" || len(got.Events) != 1 || got.Events[0].Status != "active" {
		t.Fatal(got)
	}
	if got := c.Events(ctx, now, 90, false, false); got.Source != "cache" || got.Stale || len(got.Events) != 2 || got.Events[1].Status != "planned" || calls != 1 {
		t.Fatal(got)
	}
	if got := c.Events(ctx, now, 90, true, false); got.Source != "cache" || !got.Stale || calls != 2 {
		t.Fatal(got)
	}
	if got := c.Events(ctx, now.Add(7*time.Hour), 90, false, false); !got.Stale || calls != 3 {
		t.Fatal(got)
	}
}

func TestMalformedProxyFailsBeforeFetch(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SetSetting(t.Context(), "panel.settings", `{"updateProxyUrl":"http://[::1"}`); err != nil {
		t.Fatal(err)
	}
	client := Client{Store: st, transport: transport(func(*http.Request) (*http.Response, error) {
		t.Fatal("request sent with malformed proxy")
		return nil, nil
	})}
	if _, err := client.fetch(t.Context()); err == nil {
		t.Fatal("accepted malformed proxy")
	}
}

func TestSemanticEvents(t *testing.T) {
	events, err := Parse([]byte(`{"query":{"results":{
		"未许之地2026":{"fullurl":"//prts.wiki/w/cc","printouts":{
			"分类":[{"fulltext":"分类:有活动信息的页面"},{"fulltext":"分类:危机合约"}],
			"活动开始时间":[{"timestamp":"1797364800","raw":"1/2026/12/15/20/0/0/0"}],
			"活动结束时间":[{"raw":"1/2026/12/30/3/59/0/0"}]}},
		"卫戍协议/规程":{"fullurl":"http://invalid","printouts":{
			"名称":["","卫戍协议·规程"],"分类":[{"fulltext":"分类:限时活动"}],
			"活动开始时间":[{"timestamp":"bad","raw":"1/2026/12/2/16/0/0/0"}],
			"活动结束时间":[{"raw":"1/2026/12/17/4/0/0/0"}]}},
		"沉沦者的黑流树海":{"fullurl":"https://prts.wiki/w/rerun","printouts":{
			"分类":[{"fulltext":"分类:支线故事"},{"fulltext":"分类:复刻活动"}],
			"活动开始时间":[{"raw":"1/2027/1/1/16/0/0/0"}],
			"活动结束时间":[{"raw":"1/2027/1/15/4/0/0/0"}]}},
		"重复":{"printouts":{"名称":["卫戍协议·规程"],"活动开始时间":[{"raw":"1/2026/12/2"}],"活动结束时间":[{"raw":"1/2026/12/17"}]}},
		"无效日期":{"printouts":{"活动开始时间":[{"raw":"1/2026/2/30"}],"活动结束时间":[{"raw":"1/2026/12/17"}]}}
	}}}`))
	if err != nil || len(events) != 3 {
		t.Fatal(events, err)
	}
	for i, want := range []struct{ title, start, end, category, color, link string }{
		{"卫戍协议·规程", "2026-12-02", "2026-12-17", "sidestory", "blue", "https://prts.wiki/w/" + url.PathEscape("卫戍协议/规程")},
		{"未许之地2026", "2026-12-16", "2026-12-30", "cc", "rose", "https://prts.wiki/w/cc"},
		{"沉沦者的黑流树海", "2027-01-01", "2027-01-15", "rerun", "emerald", "https://prts.wiki/w/rerun"},
	} {
		e := events[i]
		if e.ID != fmt.Sprintf("prts-%.16x", sha256.Sum256([]byte(want.title+want.start))) || e.Title != want.title || e.StartDate != want.start || e.EndDate != want.end || e.Category != want.category || e.Color != want.color || e.URL != want.link {
			t.Errorf("event %d: %+v", i, e)
		}
	}
}

func TestSemanticClassification(t *testing.T) {
	for _, tc := range []struct{ label, category, color string }{
		{"限定寻访", "banner", "violet"}, {"分类:故事集", "vignette", "amber"},
		{"分类:集成战略", "sidestory", "violet"}, {"维护公告", "maintenance", "slate"},
		{"分类:支线故事", "sidestory", "blue"}, {"SideStory", "sidestory", "blue"}, {"其他", "other", "slate"},
	} {
		if category, color := classify(tc.label); category != tc.category || color != tc.color {
			t.Errorf("%s: %s %s", tc.label, category, color)
		}
	}
}

func TestParseSideStoryDropsAndSpecialMaterials(t *testing.T) {
	urWiki := `==关卡信息==
!关卡!!推荐等级!!理智消耗!!首次掉落!!常规掉落
|-
|{{关卡链接|UR-1}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=9}}{{关卡报酬|源岩|概率掉落|60px}}{{关卡报酬|破损装置|小概率|60px}}
|-
|{{关卡链接|UR-2}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=9}}{{关卡报酬|固源岩组|概率掉落|60px}}{{关卡报酬|全新装置|小概率|60px}}
|-
|{{关卡链接|UR-4}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=12}}{{关卡报酬|装置|概率掉落|60px}}{{关卡报酬|酮凝集|小概率|60px}}
|-
|{{关卡链接|UR-5}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=12}}{{关卡报酬|固源岩|固定掉落|60px}}{{关卡报酬|糖|概率掉落|60px}}
|-
|{{关卡链接|UR-6}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=21}}{{关卡报酬|聚酸酯组|大概率|60px}}
|-
|{{关卡链接|UR-7}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=21}}{{关卡报酬|炽合金|大概率|60px}}
|-
|{{关卡链接|UR-8}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|天空氧气瓶||60px|n=21}}{{关卡报酬|晶体元件|大概率|60px}}
|-
|{{关卡链接|UR-EX-1}}
| {{关卡报酬|至纯源石|三星获得|60px}}
| {{关卡报酬|装置|固定掉落|60px}}
|}`

	drops := ParseSideStoryDrops(urWiki)
	want := []struct{ stage, mat, special string }{
		{"UR-8", "晶体元件", ""},
		{"UR-7", "炽合金", ""},
		{"UR-6", "聚酸酯组", ""},
		{"UR-5", "固源岩", "固源岩"},
		{"UR-4", "装置", "装置"},
	}
	if len(drops) != len(want) {
		t.Fatalf("got %d drops: %+v", len(drops), drops)
	}
	for i, w := range want {
		if drops[i].Stage != w.stage || drops[i].Material != w.mat || drops[i].Special != w.special {
			t.Errorf("drop[%d] = %+v, want %+v", i, drops[i], w)
		}
	}
}

func TestIsSideStoryByCategory(t *testing.T) {
	for _, category := range []string{"sidestory", "SideStory"} {
		event := domain.PRTSEvent{Title: "孤星", Category: category}
		if !IsSideStory(event) {
			t.Errorf("missed %+v", event)
		}
		event.Title = "集成战略"
		if IsSideStory(event) {
			t.Errorf("included %+v", event)
		}
	}
}
