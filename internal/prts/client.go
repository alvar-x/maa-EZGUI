package prts

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

const cacheKey = "prts.events_cache"

type Result struct {
	Events    []domain.PRTSEvent `json:"events"`
	Source    string             `json:"source"`
	FetchedAt int64              `json:"fetchedAt"`
	Stale     bool               `json:"stale"`
	Error     string             `json:"error"`
}
type Client struct {
	Store     *store.Store
	Offline   bool
	mu        sync.Mutex
	transport http.RoundTripper
}

// ParseProxyURL validates the same proxy format at settings save and fetch time.
func ParseProxyURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("无效代理")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("无效代理")
	}
	return u, nil
}

func (c *Client) fetch(ctx context.Context) ([]domain.PRTSEvent, error) {
	if c.Offline {
		return nil, errors.New("离线模拟")
	}
	tr := &http.Transport{}
	defer tr.CloseIdleConnections()
	raw, _ := c.Store.GetSetting(ctx, "panel.settings")
	var ps struct {
		Proxy string `json:"updateProxyUrl"`
	}
	if json.Unmarshal([]byte(raw), &ps) == nil && ps.Proxy != "" {
		u, err := ParseProxyURL(ps.Proxy)
		if err != nil {
			return nil, err
		}
		tr.Proxy = http.ProxyURL(u)
	}
	client := http.Client{Timeout: 8 * time.Second, Transport: cmp.Or(c.transport, http.RoundTripper(tr)), CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Scheme != "https" || r.URL.Host != "prts.wiki" || r.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	cutoff := time.Now().In(shanghai).AddDate(0, 0, -30).Format(time.DateOnly)
	query := "[[分类:有活动信息的页面]][[活动结束时间::>>" + cutoff + "]]|?分类|?名称|?活动开始时间|?活动结束时间|sort=活动开始时间|order=desc|limit=40"
	req, err := http.NewRequestWithContext(ctx, "GET", "https://prts.wiki/api.php?action=ask&format=json&query="+url.QueryEscape(query), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "maa-EZGUI/1.0 (read-only calendar)")
	resp, err := client.Do(req)
	if err != nil {
		return nil, errors.New("PRTS 请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("PRTS HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	events, err := Parse(b)
	if err != nil {
		return nil, err
	}
	today := time.Now().In(shanghai).Format(time.DateOnly)
	enriched := 0
	for i := range events {
		if enriched >= 2 {
			break
		}
		if !IsSideStory(events[i]) || events[i].StartDate > today || events[i].EndDate < today {
			continue
		}
		if drops := fetchSideStoryDrops(ctx, client, events[i].URL); len(drops) > 0 {
			events[i].StageDrops = drops
		}
		enriched++
	}
	return events, nil
}

func pageNameFromPRTSURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return ""
	}
	name := strings.TrimPrefix(u.Path, "/w/")
	if name == "" || name == u.Path {
		return ""
	}
	decoded, err := url.PathUnescape(name)
	if err != nil || strings.TrimSpace(decoded) == "" {
		return ""
	}
	return strings.TrimSpace(decoded)
}

func fetchSideStoryDrops(ctx context.Context, client http.Client, eventURL string) []domain.PRTSStageDrop {
	page := pageNameFromPRTSURL(eventURL)
	if page == "" {
		return nil
	}
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", "https://prts.wiki/api.php?action=parse&prop=wikitext&format=json&formatversion=2&page="+url.QueryEscape(page), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "maa-EZGUI/1.0 (read-only calendar)")
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	var payload struct {
		Parse struct {
			Wikitext string `json:"wikitext"`
		} `json:"parse"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return nil
	}
	return ParseSideStoryDrops(payload.Parse.Wikitext)
}

func (c *Client) Events(ctx context.Context, now time.Time, days int, refresh, cacheOnly bool) Result {
	now = now.In(shanghai)
	today, end := now.Format(time.DateOnly), now.AddDate(0, 0, min(90, max(1, days))).Format(time.DateOnly)
	if !cacheOnly {
		if c.mu.TryLock() {
			defer c.mu.Unlock()
		} else {
			cacheOnly = true
		}
	}
	var res Result
	raw, _ := c.Store.GetSetting(ctx, cacheKey)
	cached := json.Unmarshal([]byte(raw), &res) == nil && len(res.Events) > 0
	res.Source = "cache"
	res.Stale = !cached || now.Sub(time.UnixMilli(res.FetchedAt)) >= 6*time.Hour
	if !cacheOnly && (res.Stale || refresh) {
		events, err := c.fetch(ctx)
		if err != nil {
			res.Error = err.Error()
			res.Stale = true
		} else {
			res = Result{Events: events, Source: "live", FetchedAt: now.UnixMilli()}
			data, _ := json.Marshal(res)
			_ = c.Store.SetSetting(ctx, cacheKey, string(data))
			cached = true
		}
	}
	if !cached {
		res.Source = "fallback"
		res.Events = nil
		for d := now.AddDate(0, 0, -(int(now.Weekday())+6)%7); d.Format(time.DateOnly) <= end; d = d.AddDate(0, 0, 7) {
			start := d.Format(time.DateOnly)
			res.Events = append(res.Events, domain.PRTSEvent{ID: "weekly-" + start, Title: "剿灭作战周常奖励周期（参考）", Category: "other", Color: "blue", StartDate: start, EndDate: d.AddDate(0, 0, 6).Format(time.DateOnly), URL: "https://prts.wiki/w/剿灭作战"})
		}
	}
	out := []domain.PRTSEvent{}
	for _, v := range res.Events {
		if v.StartDate > end || v.EndDate < today {
			continue
		}
		v.Status = "active"
		if v.StartDate > today {
			v.Status = "planned"
		}
		out = append(out, v)
	}
	slices.SortStableFunc(out, func(a, b domain.PRTSEvent) int { return cmp.Compare(a.StartDate, b.StartDate) })
	res.Events = out
	return res
}
