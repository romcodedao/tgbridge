package bot

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/romcodedao/tgbridge/internal/telegram"
)

// TestWebhookUpdatesReachBot sends updates through the webhook listener: a wrong secret is refused,
// and messages, files and callbacks with the right one reach the bot.
func TestWebhookUpdatesReachBot(t *testing.T) {
	h := newHarness(t, nil)
	secret := strings.Repeat("test-webhook-secret", 2)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go h.b.Updates(ctx, telegram.NewWebhook(ln, "/telegram", secret))
	url := "http://" + ln.Addr().String() + "/telegram"
	send := func(sec string, u telegram.Update) int {
		body, _ := json.Marshal(u)
		req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
		req.Header.Set("X-Telegram-Bot-Api-Secret-Token", sec)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	whoami := msg(0, owner, "/whoami")
	whoami.UpdateID = 1
	if s := send("wrong-"+secret, whoami); s != 401 {
		t.Fatalf("wrong secret: status %d", s)
	}
	if s := send(secret, whoami); s != 200 {
		t.Fatalf("message: status %d", s)
	}
	eventually(t, func() bool { return h.tg.textContains("(owner)") })
	if n := len(h.tg.find("sendMessage")); n != 1 { // the refused update never reached the bot
		t.Fatalf("sendMessage calls=%d", n)
	}

	file := msg(0, owner, "")
	file.UpdateID = 2
	file.Message.Document = &telegram.Document{FileID: "webhook-file", FileName: "big.bin", FileSize: telegram.MaxDownload + 1}
	if s := send(secret, file); s != 200 {
		t.Fatalf("file: status %d", s)
	}
	eventually(t, func() bool { return h.tg.textContains("too big") })

	cb := telegram.Update{UpdateID: 3, CallbackQuery: &telegram.CallbackQuery{ID: "webhook-cb", From: telegram.User{ID: owner},
		Data: "x", Message: &telegram.Message{Chat: telegram.Chat{ID: owner, Type: "private"}}}}
	if s := send(secret, cb); s != 200 {
		t.Fatalf("callback: status %d", s)
	}
	eventually(t, func() bool { return h.tg.textContains("webhook-cb") })
}
