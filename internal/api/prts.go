package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/prts"
)

func (s *Server) handlePRTS(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	days, err := strconv.Atoi(q.Get("days"))
	if err != nil {
		days = 90
	}
	writeJSON(w, 200, s.cfg.PRTS.Events(r.Context(), time.Now(), days, q.Get("refresh") == "1", false))
}
func (s *Server) addEventTips(r *http.Request, snap *domain.OverviewSnapshot, now time.Time) {
	res := s.cfg.PRTS.Events(r.Context(), now, 7, false, true)
	if res.Source == "fallback" {
		return
	}
	today := now.In(time.FixedZone("CST", 8*3600)).Format(time.DateOnly)
	for _, event := range res.Events {
		if !prts.IsSideStory(event) || event.StartDate > today || event.EndDate < today {
			continue
		}
		code := "SideStory"
		if strings.Contains(event.Title, "复刻") {
			code = "SS复刻"
		}
		if len(event.StageDrops) > 0 {
			if prefix, _, ok := strings.Cut(event.StageDrops[0].Stage, "-"); ok && prefix != "" {
				if strings.Contains(event.Title, "复刻") {
					code = "SSReopen-" + prefix
				} else {
					code = "SS-" + prefix
				}
			}
		}
		desc := event.StartDate + " ~ " + event.EndDate
		if len(event.StartDate) == 10 && len(event.EndDate) == 10 {
			desc = event.StartDate[5:] + " ~ " + event.EndDate[5:]
		}
		snap.DailyTips = append(snap.DailyTips, domain.DailyTip{
			Code:        code,
			Title:       event.Title,
			Description: desc,
			Source:      "prts",
			StageDrops:  event.StageDrops,
		})
	}
}
