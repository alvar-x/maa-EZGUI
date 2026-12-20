package incident

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

func TestAsyncWebhook(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	received := make(chan map[string]any, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v map[string]any
		if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
			t.Error(err)
		}
		received <- v
		<-release
	}))
	defer srv.Close()
	defer close(release)
	ctx := t.Context()
	if err := st.SetSetting(ctx, "panel.settings", `{"webhookUrl":"`+srv.URL+`/bot/v2/hook/test"}`); err != nil {
		t.Fatal(err)
	}
	c := NewCollector(st, nil, nil)
	c.allowLocalWebhook = true
	done := make(chan error, 1)
	go func() {
		_, err := c.Collect(ctx, domain.IncidentCollectRequest{Category: "test", Summary: "failed"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("collection blocked by webhook")
	}
	select {
	case v := <-received:
		if v["msg_type"] != "text" {
			t.Fatal(v)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing webhook")
	}
}

func TestWebhookBlocksLoopbackAndPrivateIPs(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hit := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit <- struct{}{}
	}))
	defer srv.Close()
	if err := st.SetSetting(t.Context(), "panel.settings", `{"webhookUrl":"`+srv.URL+`"}`); err != nil {
		t.Fatal(err)
	}
	c := NewCollector(st, nil, nil)
	if _, err := c.Collect(t.Context(), domain.IncidentCollectRequest{Category: "test", Summary: "ssrf"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hit:
		t.Fatal("webhook should have rejected loopback IP")
	case <-time.After(250 * time.Millisecond):
	}
}
