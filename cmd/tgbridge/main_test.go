package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/romcodedao/tgbridge/internal/config"
	"github.com/romcodedao/tgbridge/internal/telegram"
)

func TestOrcaOnlyWhenEnabled(t *testing.T) {
	c := config.Defaults()
	if orcaFor(c) != nil {
		t.Fatal("orca_enabled=false must not construct the Orca CLI")
	}
	c.OrcaEnabled, c.OrcaCLI = true, "/o/orca"
	if o := orcaFor(c); o == nil || o.Bin != "/o/orca" {
		t.Fatalf("orca_enabled=true: got %+v", o)
	}
}

func TestWhoamiConflictHint(t *testing.T) {
	err := whoamiErr(&telegram.APIError{Code: 409, Description: "Conflict"})
	if !strings.Contains(err.Error(), "systemctl --user stop tgbridge") || !strings.Contains(err.Error(), "deleteWebhook") {
		t.Fatalf("409 needs a hint, got %v", err)
	}
	if e := errors.New("boom"); whoamiErr(e) != e {
		t.Fatal("other errors pass through")
	}
}

// fakeAPI answers every Bot API call and records the method names.
func fakeAPI(t *testing.T, webhookURL string) (*telegram.Client, *[]string) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		calls = append(calls, m)
		if m == "getWebhookInfo" {
			io.WriteString(w, `{"ok":true,"result":{"url":"`+webhookURL+`"}}`)
			return
		}
		io.WriteString(w, `{"ok":true,"result":true}`)
	}))
	t.Cleanup(srv.Close)
	return telegram.New("TOKEN", srv.URL), &calls
}

func TestUpdateSourcePollingClearsWebhook(t *testing.T) {
	tg, calls := fakeAPI(t, "https://example.com/telegram")
	src, err := updateSource(context.Background(), config.Defaults(), tg)
	if _, ok := src.(*telegram.Poller); err != nil || !ok {
		t.Fatalf("got %T %v", src, err)
	}
	if strings.Join(*calls, ",") != "getWebhookInfo,deleteWebhook" {
		t.Fatalf("calls %v", *calls)
	}
}

func TestUpdateSourcePollingFailsWhenWebhookCheckFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, `{"ok":false,"error_code":500,"description":"Internal Server Error"}`)
	}))
	t.Cleanup(srv.Close)
	if _, err := updateSource(context.Background(), config.Defaults(), telegram.New("TOKEN", srv.URL)); err == nil || !strings.Contains(err.Error(), "webhook") {
		t.Fatalf("want a startup error, got %v", err)
	}
}

func TestUpdateSourceWebhookNeedsStrongSecret(t *testing.T) {
	tg, calls := fakeAPI(t, "")
	c := config.Defaults()
	c.Updates.Mode, c.Updates.Listen, c.Updates.URL = "webhook", "127.0.0.1:0", "https://example.com/telegram"
	c.Updates.SecretFile = "/nonexistent"
	t.Setenv("TGBRIDGE_WEBHOOK_SECRET", "short")
	if _, err := updateSource(context.Background(), c, tg); err == nil || len(*calls) != 0 {
		t.Fatalf("weak secret must refuse to start without calling Telegram: %v %v", err, *calls)
	}
}

func TestUpdateSourceWebhook(t *testing.T) {
	for _, url := range []string{"https://example.com/telegram", ""} {
		tg, calls := fakeAPI(t, "")
		c := config.Defaults()
		c.Updates.Mode, c.Updates.Listen, c.Updates.URL = "webhook", "127.0.0.1:0", url
		t.Setenv("TGBRIDGE_WEBHOOK_SECRET", strings.Repeat("s", 32))
		src, err := updateSource(context.Background(), c, tg)
		if _, ok := src.(*telegram.Webhook); err != nil || !ok {
			t.Fatalf("got %T %v", src, err)
		}
		if want := map[bool]string{true: "setWebhook", false: ""}[url != ""]; strings.Join(*calls, ",") != want {
			t.Fatalf("url %q: calls %v", url, *calls)
		}
		if os.Getenv("TGBRIDGE_WEBHOOK_SECRET") != "" {
			t.Fatal("the secret must not stay in the environment")
		}
	}
}
