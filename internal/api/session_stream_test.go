package api

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestSessionStreamRevocation(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.Close()
		for {
			kind, b, err := ws.ReadMessage()
			if err != nil || ws.WriteMessage(kind, b) != nil {
				return
			}
		}
	}))
	defer upstream.Close()
	s, err := NewServer(ServerConfig{Store: st, ScreenUpstream: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()

	issue := func() string {
		t.Helper()
		token, err := s.auth.IssueSession(t.Context(), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	type streams struct {
		reader *bufio.Reader
		ws     *websocket.Conn
	}
	var clients []io.Closer
	defer func() {
		for _, c := range clients {
			c.Close()
		}
	}()
	open := func(token, path string) streams {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/v1/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, resp.Body)
		reader := bufio.NewReader(resp.Body)
		line, err := reader.ReadString('\n')
		if err != nil || line != ": connected\n" {
			t.Fatal(line, err)
		}
		if _, err := reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+path, req.Header)
		if err != nil {
			t.Fatal(err)
		}
		clients = append(clients, ws)
		return streams{reader, ws}
	}
	assertClosed := func(c streams) {
		t.Helper()
		result := make(chan error, 1)
		go func() { _, err := c.reader.ReadByte(); result <- err }()
		select {
		case err := <-result:
			if !errors.Is(err, io.EOF) {
				t.Errorf("SSE read: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("SSE still open")
		}
		c.ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		_, _, err := c.ws.ReadMessage()
		var timeout net.Error
		if err == nil || (errors.As(err, &timeout) && timeout.Timeout()) {
			t.Fatalf("WebSocket still open: %v", err)
		}
	}
	revoke := func(token, action, body string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/v1/auth/"+action, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatal(action, rec.Code, rec.Body.String())
		}
	}
	a, b := issue(), issue()
	first, other, second := open(a, "/screen-proxy/"), open(b, "/screen-proxy/"), open(a, "/?action=multiplex")
	revoke(a, "logout", "")
	assertClosed(first)
	assertClosed(second)
	s.cfg.SSE.Publish("still-connected", true)
	if line, err := other.reader.ReadString('\n'); err != nil || !strings.HasPrefix(line, "id: ") {
		t.Fatal(line, err)
	}
	if err := other.ws.WriteMessage(websocket.TextMessage, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	other.ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, data, err := other.ws.ReadMessage(); err != nil || string(data) != "hello" {
		t.Fatal(err)
	}
	// Drain the rest of the event before checking for EOF on logout-all.
	for {
		line, err := other.reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\n" {
			break
		}
	}
	third := open(issue(), "/screen-proxy/")
	revoke(b, "logout-all", "")
	assertClosed(other)
	assertClosed(third)

	if err := s.auth.SetupPassword(t.Context(), "test-current"); err != nil {
		t.Fatal(err)
	}
	token := issue()
	current, elsewhere := open(token, "/screen-proxy/"), open(issue(), "/")
	revoke(token, "password", `{"currentPassword":"test-current","newPassword":"test-replacement"}`)
	assertClosed(current)
	assertClosed(elsewhere)
}

func TestSSEHeartbeatRechecksExpiredSession(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := NewSSEHub(1)
	hub.heartbeat = 10 * time.Millisecond
	s, err := NewServer(ServerConfig{Store: st, SSE: hub})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s)
	defer server.Close()
	token, err := s.auth.IssueSession(t.Context(), httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	client.Timeout = 2 * time.Second
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/api/v1/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: s.auth.cookieName, Value: token})
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if _, err := st.DB().Exec("UPDATE session SET expires_at=0"); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil || !strings.HasPrefix(string(body), ": connected") {
		t.Fatalf("heartbeat did not close stream: %v", err)
	}
}
