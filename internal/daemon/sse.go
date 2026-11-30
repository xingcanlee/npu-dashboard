package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// SSEHub broadcasts real-time events to connected Web UI clients.
type SSEHub struct {
	mu        sync.Mutex
	clients   map[chan []byte]struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func NewSSEHub() *SSEHub {
	return &SSEHub{
		clients: map[chan []byte]struct{}{},
		done:    make(chan struct{}),
	}
}

// Close closes the hub signal channel so all active SSE connections exit promptly.
func (h *SSEHub) Close() {
	h.closeOnce.Do(func() {
		close(h.done)
	})
}

func (h *SSEHub) Broadcast(event string, payload any) {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	} else {
		body = []byte("{}")
	}
	msg := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, body))
	h.mu.Lock()
	for ch := range h.clients {
		select {
		case ch <- msg:
		default:
		}
	}
	h.mu.Unlock()
}

func (h *SSEHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := make(chan []byte, 32)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.clients, ch)
		h.mu.Unlock()
	}()

	_, _ = w.Write([]byte("event: connected\ndata: {}\n\n"))
	flusher.Flush()

	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-h.done:
			return
		case <-r.Context().Done():
			return
		case msg := <-ch:
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if _, err := w.Write([]byte(": keepalive\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
