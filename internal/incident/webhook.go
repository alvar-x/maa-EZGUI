package incident

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

func isPublicWebhookIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return false
	}
	if v4 := ip.To4(); v4 != nil && v4[0] == 100 && v4[1]&192 == 64 {
		// Reject RFC6598 CGNAT (100.64.0.0/10)
		return false
	}
	return true
}

// PublicWebhookHost checks literal hosts without DNS. The dialer also
// verifies the resolved address at connection time.
func PublicWebhookHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.Contains(host, "%") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return isPublicWebhookIP(ip)
	}
	return true
}

func (c *Collector) channels(ctx context.Context) (Channels, error) {
	var settings Channels
	raw, err := c.store.GetSetting(ctx, "panel.settings")
	if err != nil {
		return Channels{}, err
	}
	err = json.Unmarshal([]byte(raw), &settings)
	return settings, err
}

func (c *Collector) notify(inc domain.Incident, attemptDir string) {
	select {
	case c.pending <- struct{}{}:
	default:
		slog.Warn("通知并发已满，已跳过本次提醒")
		return
	}
	go func() {
		defer func() { <-c.pending }()
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		settings, err := c.channels(ctx)
		if err != nil || !settings.Enabled() {
			return
		}
		if inc.ID != "" {
			inc = failureAlert(inc, attemptDir)
		}
		if failed := settings.send(ctx, inc, c.allowLocalWebhook); len(failed) > 0 {
			slog.Warn("通知未送达", "channels", failed)
		}
	}()
}
