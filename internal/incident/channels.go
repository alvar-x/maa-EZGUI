package incident

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
)

const Mask = "********"

type ExtraChannels struct {
	TelegramToken  string `json:"telegramToken"`
	TelegramChatID string `json:"telegramChatId"`
	SMTPHost       string `json:"smtpHost"`
	SMTPFrom       string `json:"smtpFrom"`
	SMTPTo         string `json:"smtpTo"`
	SMTPPassword   string `json:"smtpPassword"`
}

type Channels struct {
	WebhookURL    string        `json:"webhookUrl"`
	Notifications ExtraChannels `json:"notifications"`
}

func (c Channels) Enabled() bool {
	return c.WebhookURL != "" || c.Notifications.TelegramToken != "" || c.Notifications.SMTPHost != ""
}

var tokenRE = regexp.MustCompile(`^[0-9]{1,20}:[a-zA-Z0-9_-]{20,100}$`)
var chatRE = regexp.MustCompile(`^(-?[0-9]{1,20}|@[a-zA-Z0-9_]{5,32})$`)
var hostRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*\.[a-zA-Z]{2,63}$`)

func (n *ExtraChannels) Validate(old ExtraChannels) error {
	n.TelegramToken = strings.TrimSpace(n.TelegramToken)
	n.TelegramChatID = strings.TrimSpace(n.TelegramChatID)
	n.SMTPHost = strings.ToLower(strings.TrimSpace(n.SMTPHost))
	n.SMTPFrom = strings.TrimSpace(n.SMTPFrom)
	n.SMTPTo = strings.TrimSpace(n.SMTPTo)
	if n.TelegramToken == Mask {
		if n.TelegramChatID != old.TelegramChatID || old.TelegramToken == "" {
			return errors.New("变更 Telegram 会话时请重新填写令牌")
		}
		n.TelegramToken = old.TelegramToken
	}
	if n.TelegramToken != "" || n.TelegramChatID != "" {
		if !tokenRE.MatchString(n.TelegramToken) || !chatRE.MatchString(n.TelegramChatID) {
			return errors.New("请检查 Telegram Bot Token 和 Chat ID")
		}
	}
	if n.SMTPPassword == Mask {
		if old.SMTPPassword == "" || n.SMTPHost != old.SMTPHost || n.SMTPFrom != old.SMTPFrom {
			return errors.New("变更邮件服务器或发件人时请重新填写授权码")
		}
		n.SMTPPassword = old.SMTPPassword
	}
	if n.SMTPHost != "" || n.SMTPFrom != "" || n.SMTPTo != "" || n.SMTPPassword != "" {
		if !hostRE.MatchString(n.SMTPHost) || len(n.SMTPHost) > 253 || !PublicWebhookHost(n.SMTPHost) || n.SMTPPassword == "" || strings.ContainsAny(n.SMTPPassword, "\r\n\x00") {
			return errors.New("请填写公网 SMTP 域名和邮件授权码")
		}
		for _, v := range []string{n.SMTPFrom, n.SMTPTo} {
			a, err := mail.ParseAddress(v)
			if err != nil || a.Address != v || strings.ContainsAny(v, "\r\n") {
				return errors.New("请填写单个有效的发件和收件邮箱")
			}
		}
	}
	return nil
}

// Validate the resolved address on the actual connection, including SMTP.
func publicDialer(local bool) *net.Dialer {
	d := &net.Dialer{Timeout: 5 * time.Second}
	if !local {
		d.Control = func(_, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil || !isPublicWebhookIP(net.ParseIP(host)) {
				return errors.New("notification address rejected")
			}
			return nil
		}
	}
	return d
}

func post(ctx context.Context, target string, body any, local bool) bool {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || (!local && !PublicWebhookHost(u.Hostname())) {
		return false
	}
	data, err := json.Marshal(body)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(data))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	tr := &http.Transport{DisableKeepAlives: true, DialContext: publicDialer(local).DialContext}
	defer tr.CloseIdleConnections()
	client := http.Client{Transport: tr, Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	return accepted(u.Hostname(), resp.Body)
}

func accepted(host string, body io.Reader) bool {
	if host == "api.telegram.org" {
		var v struct {
			OK bool `json:"ok"`
		}
		return json.NewDecoder(io.LimitReader(body, 8192)).Decode(&v) == nil && v.OK
	}
	return true
}

func (n ExtraChannels) email(ctx context.Context, title, body string) error {
	d := tls.Dialer{NetDialer: publicDialer(false), Config: &tls.Config{ServerName: n.SMTPHost, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(n.SMTPHost, "465"))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline := time.Now().Add(8 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	return n.sendMail(conn, title, body)
}

func (n ExtraChannels) sendMail(conn net.Conn, title, body string) error {
	client, err := smtp.NewClient(conn, n.SMTPHost)
	if err != nil {
		return err
	}
	defer client.Close()
	if err = client.Auth(smtp.PlainAuth("", n.SMTPFrom, n.SMTPPassword, n.SMTPHost)); err != nil {
		return err
	}
	if err = client.Mail(n.SMTPFrom); err != nil {
		return err
	}
	if err = client.Rcpt(n.SMTPTo); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n%s\r\n", n.SMTPFrom, n.SMTPTo, mime.BEncoding.Encode("UTF-8", title), body); err != nil {
		return err
	}
	return w.Close()
}

// Return channel names only. Transport errors may contain tokens or URLs.
func (c Channels) send(ctx context.Context, inc domain.Incident, local bool) []string {
	title := "maa-EZGUI · " + inc.Category
	n := c.Notifications
	var failed []string
	if c.WebhookURL != "" {
		u, err := url.Parse(c.WebhookURL)
		var body any = inc
		if err == nil {
			switch {
			case u.Hostname() == "open.feishu.cn" || strings.Contains(u.Path, "/bot/v2/hook/"):
				body = map[string]any{"msg_type": "text", "content": map[string]string{"text": title + "\n" + inc.Summary}}
			case u.Hostname() == "api.day.app" || strings.Contains(u.Hostname(), "bark") || strings.HasPrefix(u.Path, "/bark/"):
				body = map[string]string{"title": title, "body": inc.Summary}
			}
		}
		if !post(ctx, c.WebhookURL, body, local) {
			failed = append(failed, "Webhook")
		}
	}
	if n.TelegramToken != "" && !post(ctx, "https://api.telegram.org/bot"+n.TelegramToken+"/sendMessage", map[string]string{"chat_id": n.TelegramChatID, "text": title + "\n" + inc.Summary}, false) {
		failed = append(failed, "Telegram")
	}
	if n.SMTPHost != "" && n.email(ctx, title, inc.Summary) != nil {
		failed = append(failed, "邮件")
	}
	return failed
}
