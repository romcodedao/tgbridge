package telegram

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

const (
	maxWebhookBody = 1 << 20 // updates are a few KB; files arrive as file IDs
	recentUpdates  = 1024    // update_ids remembered to drop Telegram's retries
)

// Webhook is an UpdateSource that receives Telegram's webhook POSTs. It answers 200 only once the
// consumer has taken the update, and non-2xx otherwise, so Telegram keeps and retries it.
type Webhook struct {
	ln     net.Listener
	path   string
	digest [32]byte
	wait   time.Duration // how long a request waits for the consumer before 503
	ch     chan Update
	done   chan struct{}

	mu    sync.Mutex
	seen  map[int]bool // update_id → delivered (false: a request is still handing it over)
	order []int        // delivered ids, oldest first
}

// NewWebhook serves updates on ln at exactly path. secret must already be validated as strong.
func NewWebhook(ln net.Listener, path, secret string) *Webhook {
	return &Webhook{ln: ln, path: path, digest: sha256.Sum256([]byte(secret)), wait: 25 * time.Second,
		ch: make(chan Update), done: make(chan struct{}), seen: map[int]bool{}}
}

func (w *Webhook) Updates(ctx context.Context) <-chan Update {
	ctx, cancel := context.WithCancel(ctx)
	srv := &http.Server{Handler: w, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		if err := srv.Serve(w.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("webhook: %v", err)
			cancel() // close the channel so the consumer stops instead of waiting forever
		}
	}()
	go func() {
		<-ctx.Done()
		cancel()
		close(w.done)
		srv.Shutdown(context.Background()) // waits for handlers, so none sends on the closed channel
		close(w.ch)
	}()
	return w.ch
}

func (w *Webhook) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	// No ServeMux: it would clean paths and redirect, and Telegram treats a 3xx as a failure.
	if r.URL.Path != w.path {
		http.NotFound(rw, r)
		return
	}
	if r.Method != http.MethodPost {
		rw.Header().Set("Allow", http.MethodPost)
		http.Error(rw, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	got := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
	d := sha256.Sum256([]byte(got))
	if got == "" || subtle.ConstantTimeCompare(d[:], w.digest[:]) != 1 {
		http.Error(rw, "unauthorized", http.StatusUnauthorized)
		return
	}
	var u Update
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, maxWebhookBody)).Decode(&u); err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			http.Error(rw, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(rw, "bad update", http.StatusBadRequest)
		return
	}
	if u.UpdateID <= 0 {
		http.Error(rw, "bad update", http.StatusBadRequest)
		return
	}
	rw.WriteHeader(w.deliver(r.Context(), u))
}

// deliver hands u to the consumer once per update_id and returns the HTTP status for Telegram.
func (w *Webhook) deliver(ctx context.Context, u Update) int {
	w.mu.Lock()
	delivered, dup := w.seen[u.UpdateID]
	if !dup {
		w.seen[u.UpdateID] = false
	}
	w.mu.Unlock()
	switch {
	case dup && delivered:
		return http.StatusOK
	case dup: // the first request is still waiting; this retry must not be acknowledged yet
		return http.StatusServiceUnavailable
	}
	t := time.NewTimer(w.wait)
	defer t.Stop()
	select {
	case w.ch <- u:
		w.mu.Lock()
		w.seen[u.UpdateID] = true
		w.order = append(w.order, u.UpdateID)
		if len(w.order) > recentUpdates {
			delete(w.seen, w.order[0])
			w.order = w.order[1:]
		}
		w.mu.Unlock()
		return http.StatusOK
	case <-t.C:
	case <-ctx.Done():
	case <-w.done:
	}
	w.mu.Lock()
	delete(w.seen, u.UpdateID)
	w.mu.Unlock()
	return http.StatusServiceUnavailable
}

// SetWebhook points Telegram at url. Pending updates are kept (drop_pending_updates=false), and
// max_connections=1 makes Telegram send one update at a time, in order, like getUpdates.
func (c *Client) SetWebhook(ctx context.Context, url, secret string) error {
	return c.Call(ctx, "setWebhook", map[string]any{"url": url, "secret_token": secret, "allowed_updates": allowedUpdates,
		"max_connections": 1, "drop_pending_updates": false}, nil)
}

// ClearWebhook deletes a set webhook, keeping its pending updates for getUpdates, and reports whether
// one was set. getUpdates fails while a webhook is set.
func (c *Client) ClearWebhook(ctx context.Context) (bool, error) {
	var info struct {
		URL string `json:"url"`
	}
	if err := c.Call(ctx, "getWebhookInfo", map[string]any{}, &info); err != nil || info.URL == "" {
		return false, err
	}
	return true, c.Call(ctx, "deleteWebhook", map[string]any{"drop_pending_updates": false}, nil)
}
