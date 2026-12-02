package agentsvc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/gorilla/websocket"
)

// wsPair returns a server-side connection backed by a real WebSocket.
func wsPair(t *testing.T) *websocket.Conn {
	t.Helper()
	conns := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		conns <- c
	}))
	t.Cleanup(srv.Close)

	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	go func() {
		for {
			if _, _, err := client.ReadMessage(); err != nil {
				return
			}
		}
	}()
	return <-conns
}

func TestRegistryReconnectKeepsNewConnection(t *testing.T) {
	reg := NewAgentRegistry()
	first := reg.Register("a1", wsPair(t))
	second := reg.Register("a1", wsPair(t))

	// The old connection's handler exits and unregisters itself.
	reg.Unregister("a1", first)

	got, ok := reg.Get("a1")
	if !ok || got != second {
		t.Fatal("reconnected agent was removed by its old connection")
	}

	reg.Unregister("a1", second)
	if _, ok := reg.Get("a1"); ok {
		t.Fatal("agent still registered after its connection closed")
	}
}

func TestLogSubscriptionConcurrentClose(t *testing.T) {
	ac := newAgentConn(wsPair(t))

	for i := 0; i < 200; i++ {
		ch := ac.SubscribeLogs("cmd")
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				ac.HandleLogChunk(agent.LogChunk{ID: "cmd", Data: "x"})
			}
		}()
		go func() {
			defer wg.Done()
			ac.UnsubscribeLogs("cmd")
		}()
		wg.Wait()
		for range ch { // drained and closed
		}
	}
}

func TestConcurrentWrites(t *testing.T) {
	ac := newAgentConn(wsPair(t))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = ac.writeJSON(map[string]string{"type": "pong"})
		}()
	}
	wg.Wait()
}
