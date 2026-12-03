package telegram

import (
	"context"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

var testSecret = strings.Repeat("s", 32)

// startWebhook serves a Webhook on a free loopback port; cancel stops it.
func startWebhook(t *testing.T, wait time.Duration) (base string, w *Webhook, ch <-chan Update, cancel context.CancelFunc) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	w = NewWebhook(ln, "/telegram", testSecret)
	if wait > 0 {
		w.wait = wait
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return "http://" + ln.Addr().String(), w, w.Updates(ctx), cancel
}

func post(t *testing.T, url, method, secret, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if secret != "-" {
		req.Header["X-Telegram-Bot-Api-Secret-Token"] = []string{secret}
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

func recv(t *testing.T, ch <-chan Update) Update {
	t.Helper()
	select {
	case u := <-ch:
		return u
	case <-time.After(2 * time.Second):
		t.Fatal("no update delivered")
		return Update{}
	}
}

func TestWebhookDeliversUpdate(t *testing.T) {
	base, _, ch, _ := startWebhook(t, 0)
	got := make(chan Update, 1)
	go func() { got <- recv(t, ch) }()
	body := `{"update_id":42,"message":{"message_id":1,"chat":{"id":123456789,"type":"private"},"text":"hi"}}`
	if r := post(t, base+"/telegram", "POST", testSecret, body); r.StatusCode != 200 {
		t.Fatalf("status %d", r.StatusCode)
	}
	if u := <-got; u.UpdateID != 42 || u.Message == nil || u.Message.Text != "hi" {
		t.Fatalf("got %+v", u)
	}
}

func TestWebhookRejects(t *testing.T) {
	base, _, ch, _ := startWebhook(t, 0)
	good := `{"update_id":1}`
	cases := []struct {
		name, path, method, secret, body string
		want                             int
	}{
		{"trailing slash", "/telegram/", "POST", testSecret, good, 404},
		{"prefix", "/telegramx", "POST", testSecret, good, 404},
		{"dot segment", "/x/../telegram", "POST", testSecret, good, 404},
		{"root", "/", "POST", testSecret, good, 404},
		{"GET", "/telegram", "GET", testSecret, "", 405},
		{"missing secret", "/telegram", "POST", "-", good, 401},
		{"empty secret", "/telegram", "POST", "", good, 401},
		{"wrong secret", "/telegram", "POST", strings.Repeat("t", 32), good, 401},
		{"secret prefix", "/telegram", "POST", testSecret[:31], good, 401},
		{"too big", "/telegram", "POST", testSecret, `{"update_id":1,"x":"` + strings.Repeat("a", 2<<20) + `"}`, 413},
		{"bad json", "/telegram", "POST", testSecret, "{", 400},
		{"no update_id", "/telegram", "POST", testSecret, `{"message":{}}`, 400},
	}
	for _, c := range cases {
		r := post(t, base+c.path, c.method, c.secret, c.body)
		if r.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", c.name, r.StatusCode, c.want)
		}
		if c.want == 405 && r.Header.Get("Allow") != "POST" {
			t.Errorf("%s: Allow %q", c.name, r.Header.Get("Allow"))
		}
	}
	select {
	case u := <-ch:
		t.Fatalf("a rejected request delivered %+v", u)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestWebhookDropsDuplicate(t *testing.T) {
	base, _, ch, _ := startWebhook(t, 0)
	n := make(chan int, 10)
	go func() {
		for u := range ch {
			n <- u.UpdateID
		}
	}()
	for range 2 {
		if r := post(t, base+"/telegram", "POST", testSecret, `{"update_id":5}`); r.StatusCode != 200 {
			t.Fatalf("status %d", r.StatusCode)
		}
	}
	post(t, base+"/telegram", "POST", testSecret, `{"update_id":6}`)
	if a, b := <-n, <-n; a != 5 || b != 6 {
		t.Fatalf("got %d, %d; want 5, 6 (duplicate must be dropped)", a, b)
	}
}

func TestWebhookBusyAnswers503ThenAcceptsRetry(t *testing.T) {
	base, _, ch, _ := startWebhook(t, 50*time.Millisecond)
	if r := post(t, base+"/telegram", "POST", testSecret, `{"update_id":9}`); r.StatusCode != 503 {
		t.Fatalf("busy: status %d, want 503", r.StatusCode)
	}
	got := make(chan Update, 1)
	go func() { got <- recv(t, ch) }()
	if r := post(t, base+"/telegram", "POST", testSecret, `{"update_id":9}`); r.StatusCode != 200 {
		t.Fatalf("retry: status %d, want 200", r.StatusCode)
	}
	if u := <-got; u.UpdateID != 9 {
		t.Fatalf("got %+v", u)
	}
}

func TestWebhookRetryWhileInFlightAnswers503(t *testing.T) {
	base, _, ch, _ := startWebhook(t, time.Second)
	first := make(chan int, 1)
	go func() { first <- post(t, base+"/telegram", "POST", testSecret, `{"update_id":7}`).StatusCode }()
	time.Sleep(100 * time.Millisecond)
	if r := post(t, base+"/telegram", "POST", testSecret, `{"update_id":7}`); r.StatusCode != 503 {
		t.Fatalf("in-flight retry: status %d, want 503", r.StatusCode)
	}
	if u := recv(t, ch); u.UpdateID != 7 {
		t.Fatalf("got %+v", u)
	}
	if s := <-first; s != 200 {
		t.Fatalf("first: status %d", s)
	}
}

func TestWebhookServeFailureClosesChannel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close() // Serve fails at once
	w := NewWebhook(ln, "/telegram", testSecret)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	select {
	case _, ok := <-w.Updates(ctx):
		if ok {
			t.Fatal("unexpected update")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel not closed after Serve failed")
	}
}

func TestWebhookShutdownAnswers503AndClosesChannel(t *testing.T) {
	base, _, ch, cancel := startWebhook(t, time.Minute)
	status := make(chan int, 1)
	go func() { status <- post(t, base+"/telegram", "POST", testSecret, `{"update_id":3}`).StatusCode }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if s := <-status; s != 503 {
		t.Fatalf("status %d, want 503", s)
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("update delivered during shutdown")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel not closed after shutdown")
	}
}

func TestSetWebhookKeepsQueueAndSendsSecret(t *testing.T) {
	c, r := fake(t, func(string, map[string]any, int) (int, string) { return 200, `{"ok":true,"result":true}` })
	if err := c.SetWebhook(context.Background(), "https://example.com/telegram", testSecret); err != nil {
		t.Fatal(err)
	}
	b := r.calls[0].Body
	if r.calls[0].Method != "setWebhook" || b["url"] != "https://example.com/telegram" || b["secret_token"] != testSecret ||
		b["drop_pending_updates"] != false || b["max_connections"] != float64(1) || len(b["allowed_updates"].([]any)) != len(allowedUpdates) {
		t.Fatalf("got %+v", r.calls[0])
	}
}

func TestClearWebhook(t *testing.T) {
	for _, url := range []string{"", "https://example.com/telegram"} {
		c, r := fake(t, func(m string, _ map[string]any, _ int) (int, string) {
			if m == "getWebhookInfo" {
				return 200, `{"ok":true,"result":{"url":"` + url + `","pending_update_count":3}}`
			}
			return 200, `{"ok":true,"result":true}`
		})
		had, err := c.ClearWebhook(context.Background())
		if err != nil || had != (url != "") {
			t.Fatalf("%q: had=%v err=%v", url, had, err)
		}
		if url == "" {
			if len(r.calls) != 1 {
				t.Fatalf("no webhook set: want only getWebhookInfo, got %+v", r.calls)
			}
			continue
		}
		if len(r.calls) != 2 || r.calls[1].Method != "deleteWebhook" || r.calls[1].Body["drop_pending_updates"] != false {
			t.Fatalf("got %+v", r.calls)
		}
	}
}
