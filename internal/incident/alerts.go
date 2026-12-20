package incident

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"syscall"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

var loginExpired = regexp.MustCompile(`(?i)login[ _-]?(expired|invalid)|please log in again|登录(已)?(失效|过期)|请重新登[录陆]`)
var forcedUpdate = regexp.MustCompile(`(?i)mandatory update|client version (is )?too old|game[ _-]?update[ _-]?required|客户端版本过低|游戏需要更新|请更新游戏客户端`)

func logTail(dir, name string) string {
	if dir == "" {
		return ""
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return ""
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	const limit = 64 << 10
	b, _ := io.ReadAll(io.NewSectionReader(f, max(0, info.Size()-limit), limit))
	return string(b)
}

// Keep original evidence local. Only fixed labels and generated metadata may leave the panel.
func failureAlert(inc domain.Incident, attemptDir string) domain.Incident {
	alert := domain.Incident{ID: inc.ID, CreatedAt: inc.CreatedAt, Severity: "error", Category: inc.Category}
	switch inc.Category {
	case "update_maa":
		alert.Summary = "MAA 更新失败，请检查更新中心。"
	case "update_apk":
		alert.Summary = "游戏更新失败，请检查更新中心。"
	case "device_boot", "device_shutdown", "device_screen", "boot":
		alert.Summary = "设备操作失败，请检查设备状态。"
	default:
		switch inc.Category {
		case "setup", "process", "task", "task_summary", "incomplete", "execution", "interrupted", "simulated", "cancelled":
		default:
			alert.Category = "failure"
		}
		alert.Summary = "任务执行异常，请查看故障中心。"
		for _, line := range []string{inc.Summary, logTail(attemptDir, "stderr.log"), logTail(attemptDir, "stdout.log")} {
			if loginExpired.MatchString(line) {
				alert.Category = "login_expired"
				alert.Summary = "游戏登录可能已失效，请打开投屏重新登录。"
				break
			}
			if forcedUpdate.MatchString(line) {
				alert.Category = "game_update_required"
				alert.Summary = "游戏可能要求强制更新，请检查更新中心。"
				break
			}
		}
	}
	return alert
}

const monitorKey = "notifications.monitor.v1"

type monitorState struct {
	Through  int64
	Failures int
	Low      bool
}

// Only final run outcomes count. A retry, cancellation or manual deferral is not a failure.
func (c *Collector) check(ctx context.Context, now int64, free *uint64) ([]domain.Incident, error) {
	raw, err := c.store.GetSetting(ctx, monitorKey)
	state := monitorState{Through: now - time.Minute.Milliseconds()}
	if err == nil {
		if err = json.Unmarshal([]byte(raw), &state); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	rows, err := c.store.DB().QueryContext(ctx, `SELECT status FROM run WHERE finished_at>? AND finished_at<=?
 AND (status IN ('succeeded','failed') OR (origin='schedule' AND status='expired')) ORDER BY finished_at,rowid`, state.Through, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var alerts []domain.Incident
	add := func(category, summary string) {
		alerts = append(alerts, domain.Incident{Category: category, Summary: summary, Severity: "warning", CreatedAt: now})
	}
	skipped := 0
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return nil, err
		}
		switch status {
		case "expired":
			skipped++
		case "succeeded":
			state.Failures = 0
		case "failed":
			if state.Failures < 3 {
				state.Failures++
				if state.Failures == 3 {
					add("consecutive_failures", "任务已连续失败 3 次，请查看故障中心。")
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if skipped > 0 {
		add("schedule_skipped", fmt.Sprintf("有 %d 个排程任务过期或被独占排班跳过。", skipped))
	}
	if free != nil {
		low := *free < 5<<30
		if low && !state.Low {
			add("low_disk", "面板数据盘可用空间不足 5 GiB，请及时清理。")
		}
		state.Low = low
	}
	state.Through = now
	b, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	if err = c.store.SetSetting(ctx, monitorKey, string(b)); err != nil {
		return nil, err
	}
	return alerts, nil
}

func (c *Collector) Monitor(ctx context.Context, dir string) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		settings, err := c.channels(ctx)
		if err == nil && settings.Enabled() {
			var stat syscall.Statfs_t
			var free *uint64
			if syscall.Statfs(dir, &stat) == nil {
				v := stat.Bavail * uint64(stat.Bsize)
				free = &v
			}
			// Leave a small margin for the coordinator's finishing transaction.
			alerts, err := c.check(ctx, time.Now().Add(-time.Second).UnixMilli(), free)
			if err != nil && ctx.Err() == nil {
				slog.Warn("异常通知检查失败")
			}
			for _, alert := range alerts {
				c.notify(alert, "")
			}
		} else if err == nil {
			if _, err := c.store.GetSetting(ctx, monitorKey); err == nil {
				_, _ = c.store.DB().ExecContext(ctx, "DELETE FROM setting WHERE key=?", monitorKey)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
