package realtime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"
	"nhooyr.io/websocket/wsjson"
)

func TestReceiveOnlyClient(t *testing.T) {
	if testing.Short() {
		t.Skip("exercises two real 30-second ping intervals")
	}
	t.Parallel()
	h := NewHub()
	go h.Run()
	defer h.Stop()
	server := httptest.NewServer(http.HandlerFunc(h.HandleWebSocket))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": {"http://wails.localhost"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()

	// Read handles pings like a browser. Send no application data to the hub.
	// A 60-second read deadline used to disconnect this client before delivery.
	timer := time.AfterFunc(62*time.Second, func() {
		h.Broadcast(Event{Type: "printer_state_updated"})
	})
	defer timer.Stop()
	var got Event
	if err := wsjson.Read(ctx, conn, &got); err != nil {
		t.Fatalf("waiting for an update on the original connection: %v", err)
	}
	if got.Type != "printer_state_updated" {
		t.Fatalf("unexpected event %q", got.Type)
	}
}

func TestHubStopReleasesHandler(t *testing.T) {
	t.Parallel()
	h := NewHub()
	go h.Run()
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		h.HandleWebSocket(w, r)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		h.Stop()
		t.Fatal(err)
	}
	defer conn.CloseNow()
	conn.CloseRead(ctx)
	h.Stop()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("WebSocket handler blocked on hub shutdown")
	}
}
