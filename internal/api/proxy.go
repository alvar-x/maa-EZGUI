package api

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"
)

// NewScreenProxy builds an authenticated HTTP + WebSocket reverse proxy forwarding
// `/screen-proxy/*` to local loopback ws-scrcpy (default http://127.0.0.1:8000),
// stripping panel credentials from outbound requests and Set-Cookie from upstream responses.
func NewScreenProxy(upstream string) (http.Handler, error) {
	if upstream == "" {
		upstream = "http://127.0.0.1:8000"
	}
	target, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	basePath := strings.TrimRight(target.Path, "/")
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			// Never leak panel cookies or bearer tokens to upstream ws-scrcpy.
			pr.Out.Header.Del("Cookie")
			pr.Out.Header.Del("Authorization")

			trimmed := strings.TrimPrefix(pr.In.URL.Path, "/screen-proxy")
			cleaned := path.Clean("/" + trimmed)
			if strings.HasSuffix(trimmed, "/") && cleaned != "/" {
				cleaned += "/"
			}
			pr.Out.URL.Path = basePath + cleaned
			pr.Out.URL.RawPath = ""
			pr.Out.Host = target.Host
		},
		ModifyResponse: func(resp *http.Response) error {
			// Prevent upstream ws-scrcpy from setting cookies on the panel origin.
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"error":  "screen_upstream_unavailable",
				"detail": "投屏服务暂未就绪，请先点击「打开游戏」或「打开屏幕」",
			})
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "..") {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_path"})
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			w = screenUpgradeWriter{w, r.Context()}
		}
		proxy.ServeHTTP(w, r)
	}), nil
}

// ReverseProxy closes the upstream on cancellation. Close the hijacked
// downstream too, including when the copier is blocked writing to a slow client.
type screenUpgradeWriter struct {
	http.ResponseWriter
	ctx context.Context
}

func (w screenUpgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		context.AfterFunc(w.ctx, func() { _ = conn.Close() })
	}
	return conn, rw, err
}
