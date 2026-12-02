package bot

import (
	"context"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/romcodedao/tgbridge/internal/store"
	"github.com/romcodedao/tgbridge/internal/telegram"
)

func (v Value) String() string {
	if v.Value == "" {
		return "Claude's default"
	}
	return v.Value + " (" + string(v.Source) + ")"
}

func uptime(d time.Duration) string {
	if d < time.Minute {
		return "under 1m"
	}
	return strings.TrimSuffix(d.Truncate(time.Minute).String(), "0s")
}

func (b *Bot) panelText(thread int) string {
	s, br := b.Settings(thread), b.BridgeStatus()
	var sb strings.Builder
	switch {
	case thread == 0:
		sb.WriteString("<b>General</b>\nButtons set the model and effort for topics without their own choice. Mode comes from config.yaml.")
	case s.Kind == store.KindHandoff:
		sb.WriteString("<b>This topic</b> — handed-off Orca session")
	case s.Kind == "":
		sb.WriteString("<b>This topic</b> — not a session")
	default:
		fmt.Fprintf(&sb, "<b>This topic</b> — %s\nFolder: <code>%s</code>\nMode: %s\nModel: %s\nEffort: %s\nContext: %dk tokens · %s",
			esc(s.Title), esc(s.Cwd), esc(s.Mode.String()), esc(s.Model.String()), esc(s.Effort.String()), s.ContextTokens/1000, s.State)
	}
	orca := "off"
	if br.Orca {
		orca = "on"
	}
	fmt.Fprintf(&sb, "\n\n<b>Bridge</b>\ntgbridge %s · up %s · %s · Orca %s\nSessions: %d open, %d running\nDefaults: mode %s, model %s, effort %s",
		esc(br.Version), uptime(br.Uptime), br.Transport, orca, br.OpenSessions, br.Running,
		esc(br.Mode.String()), esc(br.Model.String()), esc(br.Effort.String()))
	return sb.String()
}

func (b *Bot) panelKeyboard(thread int) *telegram.InlineKeyboard {
	s := b.Settings(thread)
	if thread != 0 && s.Kind != store.KindEngine {
		return nil
	}
	own := func(v Value) bool { return v.Source == SourceTopic || (thread == 0 && v.Source == SourceGeneral) }
	row := func(key string, opts []string, cur Value, def bool) []telegram.InlineButton {
		if def {
			opts = append(slices.Clone(opts), "default")
		}
		var r []telegram.InlineButton
		for _, o := range opts {
			text := o
			if (o == "default" && !own(cur)) || (o != "default" && own(cur) && cur.Value == o) {
				text = "✓ " + o
			}
			r = append(r, telegram.InlineButton{Text: text, CallbackData: fmt.Sprintf("s:%d:%s:%s", thread, key, o)})
		}
		return r
	}
	var rows [][]telegram.InlineButton
	if thread != 0 {
		// mode has no "default" button: it always shows its current value
		rows = append(rows, row("mode", []string{"ask", "auto", "full"}, Value{s.Mode.Value, SourceTopic}, false))
	}
	rows = append(rows, row("model", models, s.Model, true), row("effort", efforts, s.Effort, true))
	return &telegram.InlineKeyboard{InlineKeyboard: rows}
}

func (b *Bot) showPanel(ctx context.Context, thread int) {
	b.replyHTML(ctx, thread, b.panelText(thread), b.panelKeyboard(thread))
}

// onSettingsCallback handles s:<thread>:<key>:<value>.
func (b *Bot) onSettingsCallback(ctx context.Context, q *telegram.CallbackQuery, rest string) {
	f := strings.SplitN(rest, ":", 3)
	if len(f) != 3 {
		b.tg.AnswerCallbackQuery(ctx, q.ID, "")
		return
	}
	thread, err := strconv.Atoi(f[0])
	if err != nil { // never fall through to thread 0, the General defaults
		b.tg.AnswerCallbackQuery(ctx, q.ID, "")
		return
	}
	if err := b.SetSetting(thread, f[1], f[2]); err != nil {
		b.tg.AnswerCallbackQuery(ctx, q.ID, err.Error())
		return
	}
	b.tg.AnswerCallbackQuery(ctx, q.ID, "✅ "+f[1]+" "+f[2])
	if q.Message != nil {
		err := b.tg.EditMessageText(ctx, b.chat(), q.Message.MessageID, b.panelText(thread), "HTML", b.panelKeyboard(thread))
		if err != nil && !strings.Contains(err.Error(), "message is not modified") { // a no-op press, e.g. default when already default
			log.Printf("settings panel edit: %v", err)
		}
	}
}
