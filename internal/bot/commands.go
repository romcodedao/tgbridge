package bot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/romcodedao/tgbridge/internal/config"
	"github.com/romcodedao/tgbridge/internal/store"
	"github.com/romcodedao/tgbridge/internal/telegram"
)

// botCommand is one slash command: /help renders it and Telegram's menu lists its Name.
type botCommand struct {
	Name    string
	Aliases []string
	Args    string // raw, unescaped
	Desc    string
	Orca    bool
}

var commandList = []botCommand{
	{Name: "new", Args: "[path] <task>", Desc: "new session (optionally in a folder)"},
	{Name: "sessions", Desc: "list sessions"},
	{Name: "status", Args: "<orca-session>", Desc: "last messages of an Orca agent", Orca: true},
	{Name: "stop", Desc: "interrupt the running turn"},
	{Name: "reset", Aliases: []string{"clear"}, Desc: "fresh conversation in this topic"},
	{Name: "mode", Args: "ask|auto|full", Desc: "how much Claude may do without asking (this topic)"},
	{Name: "model", Args: "opus|sonnet|haiku", Desc: "model for this topic (in General: the default for all topics)"},
	{Name: "effort", Args: "low|medium|high", Desc: "thinking effort for this topic (in General: the default for all topics)"},
	{Name: "settings", Aliases: []string{"status"}, Desc: "this topic's settings and bridge status, with buttons"},
	{Name: "compact", Desc: "shrink this conversation's context"},
	{Name: "close", Aliases: []string{"exit"}, Desc: "end this session"},
	{Name: "handoff", Args: "off", Desc: "stop forwarding a handed-off Orca session", Orca: true},
	{Name: "whoami", Desc: "your Telegram user ID"},
	{Name: "help", Desc: "list the commands"},
}

func (c botCommand) line() string {
	s := "/" + c.Name
	for _, a := range c.Aliases {
		s += " or /" + a
	}
	if c.Args != "" {
		s += " " + esc(c.Args)
	}
	return s + " — " + c.Desc
}

func (b *Bot) helpText() string {
	var base, orca []string
	for _, c := range commandList {
		switch {
		case c.Name == "help": // the menu entry only; /help does not list itself
		case c.Orca:
			orca = append(orca, c.line())
		default:
			base = append(base, c.line())
		}
	}
	s := `<b>tgbridge</b> — Claude Code from Telegram
Send any message in General to start a new session (one topic each). Messages in a topic continue it.

` + strings.Join(base, "\n")
	if b.cfg.OrcaEnabled {
		s += "\n\n<b>Orca</b> (orca_enabled)\n/sessions also lists Orca agents, with 📲 Hand off buttons\n" + strings.Join(orca, "\n")
	}
	return s
}

func (b *Bot) menuCommands() []telegram.BotCommand {
	alias := map[string]bool{}
	for _, c := range commandList {
		for _, a := range c.Aliases {
			alias[a] = true
		}
	}
	var out []telegram.BotCommand
	for _, c := range commandList {
		// skip a name that is also an alias (Orca /status): the menu can't pass its argument, and bare /status is /settings
		if (!c.Orca || b.cfg.OrcaEnabled) && !alias[c.Name] {
			out = append(out, telegram.BotCommand{Command: c.Name, Description: c.Desc})
		}
	}
	return out
}

const orcaOff = "The Orca integration is off (orca_enabled in config.yaml)."

// bridgeCommands stay with tgbridge in a handoff topic; the rest belong to the Claude in the terminal.
var bridgeCommands = map[string]bool{"/whoami": true, "/start": true, "/help": true, "/new": true, "/sessions": true,
	"/settings": true, "/status": true, "/close": true, "/exit": true, "/handoff": true}

// handoffCommand handles cmd in a handoff topic; false means "type it into the terminal".
func (b *Bot) handoffCommand(ctx context.Context, thread int, cmd, arg string) bool {
	switch {
	case b.hand == nil: // route explains that handoff is unavailable
		return false
	case cmd == "/stop":
		b.reply(ctx, b.chat(), thread, b.hand.Interrupt(ctx, thread))
	case (cmd == "/model" || cmd == "/effort") && arg == "":
		b.reply(ctx, b.chat(), thread, "Usage: "+cmd+" <value>. It is typed into the Orca terminal; without a value Claude opens a picker that Telegram can't show.")
	default:
		return false
	}
	return true
}

// command handles a slash command; false means "not ours, send it to Claude".
func (b *Bot) command(ctx context.Context, m *telegram.Message, cmd, arg string) bool {
	thread := m.MessageThreadID
	if tp, ok := b.st.Topic(thread); ok && thread != 0 && tp.Kind == store.KindHandoff && !bridgeCommands[cmd] {
		return b.handoffCommand(ctx, thread, cmd, arg)
	}
	if (cmd == "/status" && arg != "" || cmd == "/handoff") && b.orca == nil {
		b.reply(ctx, b.chat(), thread, orcaOff)
		return true
	}
	switch cmd {
	case "/whoami":
		b.reply(ctx, b.chat(), thread, fmt.Sprintf("Your user ID: %d (owner)", m.From.ID))
	case "/start", "/help":
		b.replyHTML(ctx, thread, b.helpText(), nil)
	case "/new":
		model, effort, rest, ok := parsePrefix(arg)
		if ok {
			arg = rest
		}
		cwd, task := b.cfg.DefaultCwd, arg
		if first, rest, _ := strings.Cut(arg, " "); first != "" {
			if st, err := os.Stat(expand(first)); err == nil && st.IsDir() {
				cwd, task = expand(first), strings.TrimSpace(rest)
			}
		}
		if task == "" {
			b.reply(ctx, b.chat(), thread, "Usage: /new [path] <task>")
			return true
		}
		b.newSession(ctx, cwd, titleFrom(task), task, nil, model, effort)
	case "/sessions":
		b.sessions(ctx, thread)
	case "/settings", "/status":
		if arg == "" || cmd == "/settings" {
			b.showPanel(ctx, thread)
			return true
		}
		out, err := b.orca.Read(ctx, arg, 10)
		if err != nil {
			b.reply(ctx, b.chat(), thread, "orca: "+err.Error())
			return true
		}
		b.tg.SendRichMessage(ctx, b.chat(), thread, telegram.RichMessage{Blocks: []telegram.Block{telegram.Pre(tailRunes(out, 3500), "")}}, nil)
	case "/stop":
		if !b.stopThread(ctx, thread) {
			b.reply(ctx, b.chat(), thread, "Nothing is running here.")
		}
	case "/mode":
		b.setMode(ctx, thread, arg)
	case "/model":
		b.setChoice(ctx, thread, "model", arg)
	case "/effort":
		b.setChoice(ctx, thread, "effort", arg)
	case "/reset", "/clear":
		if thread == 0 {
			b.reply(ctx, b.chat(), 0, "Use /reset inside a session topic.")
			return true
		}
		b.mgr.Close(key(thread))
		b.clearGrants(thread)
		b.removeUploads(thread)
		b.st.UpdateTopic(thread, func(t *store.Topic) {
			t.ClaudeSessionID, t.ContextTokens, t.SoftWarned, t.CarryOver = "", 0, false, ""
		})
		b.reply(ctx, b.chat(), thread, "🆕 Fresh conversation in this topic.")
	case "/compact":
		if thread != 0 {
			b.compact(ctx, thread)
		}
	case "/close", "/exit":
		b.closeThread(ctx, thread)
	case "/handoff":
		tp, ok := b.st.Topic(thread)
		if !ok || tp.Kind != store.KindHandoff || b.hand == nil {
			b.reply(ctx, b.chat(), thread, "To hand off an Orca session use /sessions, or say \"notify me on Telegram\" inside that session.")
			return true
		}
		if arg == "off" {
			b.hand.Off(ctx, thread, false)
		} else {
			b.reply(ctx, b.chat(), thread, "This session is already handed off. Use /handoff off to stop.")
		}
	default:
		return false
	}
	return true
}

// mode, model and effort are the topic's resolved values (see topicsettings.go).
func (b *Bot) mode(tp store.Topic) string   { return b.modeValue(tp).Value }
func (b *Bot) model(tp store.Topic) string  { return b.modelValue(tp).Value }
func (b *Bot) effort(tp store.Topic) string { return b.effortValue(tp).Value }

var modeHelp = map[string]string{
	"ask":  "ask: read-only tools run freely; anything else asks you here",
	"auto": "auto: Claude Code's auto mode decides; only risky actions ask you",
	"full": "full: no permission prompts at all (secret files stay blocked)",
}

func (b *Bot) setMode(ctx context.Context, thread int, arg string) {
	tp, ok := b.st.Topic(thread)
	if thread == 0 || !ok || tp.Kind != store.KindEngine {
		b.reply(ctx, b.chat(), thread, "Use /mode inside a session topic. New sessions start in "+b.cfg.Engine.PermissionMode+" (engine.permission_mode in config).")
		return
	}
	if _, valid := config.PermissionModes[arg]; !valid {
		b.reply(ctx, b.chat(), thread, "Usage: /mode ask|auto|full\nNow: "+modeHelp[b.mode(tp)])
		return
	}
	if err := b.SetSetting(thread, "mode", arg); errors.Is(err, ErrBusy) {
		b.reply(ctx, b.chat(), thread, "Claude is still working; send /mode again when this turn finishes.")
		return
	} else if err != nil {
		b.reply(ctx, b.chat(), thread, "/mode: "+err.Error())
		return
	}
	b.reply(ctx, b.chat(), thread, "✅ Mode "+modeHelp[arg])
}

var models, efforts = []string{"opus", "sonnet", "haiku"}, []string{"low", "medium", "high"}

// applyChoice saves a model/effort on an engine topic ("" keeps, "default" clears) and
// closes the process so the next message resumes the session with it.
func (b *Bot) applyChoice(thread int, model, effort string) (changed bool) {
	if tp, ok := b.st.Topic(thread); !ok || tp.Kind != store.KindEngine {
		return false
	}
	set := func(dst *string, v string) {
		switch v {
		case "":
			return
		case "default":
			v = ""
		}
		changed = changed || *dst != v
		*dst = v
	}
	b.st.UpdateTopic(thread, func(t *store.Topic) { set(&t.Model, model); set(&t.Effort, effort) })
	if changed {
		b.mgr.Close(key(thread))
	}
	return changed
}

// setChoice handles /model and /effort (kind "model" or "effort"): thread 0 sets the default for topics without their own choice.
func (b *Bot) setChoice(ctx context.Context, thread int, kind, arg string) {
	opts, cmd, short := models, "/model", "m"
	if kind == "effort" {
		opts, cmd, short = efforts, "/effort", "e"
	}
	tp, ok := b.st.Topic(thread)
	d := b.st.Defaults()
	cur, def := b.model(tp), d.Model
	if kind == "effort" {
		cur, def = b.effort(tp), d.Effort
	} else if def == "" {
		def = b.cfg.Model
	}
	label := strings.ToUpper(kind[:1]) + kind[1:]
	blank := func(v string) string {
		if v == "" {
			return "Claude's default"
		}
		return v
	}
	engine := ok && tp.Kind == store.KindEngine
	if arg != "default" && !slices.Contains(opts, arg) {
		if thread != 0 && !engine {
			b.reply(ctx, b.chat(), thread, "Use "+cmd+" inside a session topic or in General.")
			return
		}
		text := fmt.Sprintf("%s: %s (default: %s)", label, blank(cur), blank(def))
		if thread == 0 {
			text = fmt.Sprintf("%s for topics without their own choice: %s", label, blank(def))
		}
		if arg != "" {
			text = "Usage: " + cmd + " " + strings.Join(opts, "|") + "|default\n" + text
		}
		var row []telegram.InlineButton
		for _, v := range append(slices.Clone(opts), "default") {
			row = append(row, telegram.InlineButton{Text: v, CallbackData: fmt.Sprintf("%s:%d:%s", short, thread, v)})
		}
		b.replyHTML(ctx, thread, esc(text), &telegram.InlineKeyboard{InlineKeyboard: [][]telegram.InlineButton{row}})
		return
	}
	val := arg
	if arg == "default" {
		val = ""
	}
	if thread == 0 {
		fallback := ""
		if kind == "model" {
			fallback = b.cfg.Model
		}
		if err := b.SetSetting(0, kind, arg); err != nil {
			b.reply(ctx, b.chat(), 0, cmd+": "+err.Error())
			return
		}
		shown := blank(val)
		if arg == "default" {
			shown = "default (" + blank(fallback) + ")"
		}
		b.reply(ctx, b.chat(), 0, "✅ Topics without their own choice now use "+kind+" "+shown)
		return
	}
	if !engine {
		b.reply(ctx, b.chat(), thread, "Use "+cmd+" inside a session topic or in General.")
		return
	}
	if err := b.SetSetting(thread, kind, arg); errors.Is(err, ErrBusy) {
		b.reply(ctx, b.chat(), thread, "Claude is still working; send "+cmd+" again when this turn finishes.")
		return
	} else if err != nil {
		b.reply(ctx, b.chat(), thread, cmd+": "+err.Error())
		return
	}
	tp, _ = b.st.Topic(thread)
	msg := "✅ " + label + " " + blank(val)
	if arg == "default" {
		now := b.model(tp)
		if kind == "effort" {
			now = b.effort(tp)
		}
		msg = "✅ " + label + " back to default (" + blank(now) + ")"
	}
	b.reply(ctx, b.chat(), thread, msg+" for this topic")
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") {
		h, _ := os.UserHomeDir()
		return h + p[1:]
	}
	return p
}

func tailRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}

func (b *Bot) closeThread(ctx context.Context, thread int) {
	tp, ok := b.st.Topic(thread)
	if thread == 0 || !ok {
		b.reply(ctx, b.chat(), thread, "Use /close inside a session topic.")
		return
	}
	if tp.Kind == store.KindHandoff {
		kb := &telegram.InlineKeyboard{InlineKeyboard: [][]telegram.InlineButton{{
			{Text: "Stop handoff only", CallbackData: fmt.Sprintf("x:%d:0", thread)},
			{Text: "Also close the terminal", CallbackData: fmt.Sprintf("x:%d:1", thread)},
		}}}
		b.replyHTML(ctx, thread, "End this handoff?", kb)
		return
	}
	b.mgr.Close(key(thread))
	b.clearGrants(thread)
	b.removeUploads(thread)
	b.st.UpdateTopic(thread, func(t *store.Topic) { t.Closed = true })
	b.reply(ctx, b.chat(), thread, "✅ Session closed.")
	b.tg.MarkTopicClosed(ctx, b.chat(), thread, tp.Title)
	b.audit.Log("close", map[string]any{"thread": thread})
}

func (b *Bot) topicLink(thread int) string {
	return fmt.Sprintf("https://t.me/%s/%d", b.user, thread)
}

func (b *Bot) sessions(ctx context.Context, thread int) {
	var sb strings.Builder
	sb.WriteString("<b>Telegram sessions</b>\n")
	n, stale := 0, false
	for _, tp := range b.st.Topics() {
		if tp.Closed {
			continue
		}
		n++
		state := b.runState(tp.ThreadID)
		if tp.Kind == store.KindHandoff {
			state = "handed off"
			if b.hand == nil {
				state, stale = "handoff, Orca off", true
			}
		}
		fmt.Fprintf(&sb, "• <a href=\"%s\">%s</a> — %s, ctx %dk, %s ago\n", b.topicLink(tp.ThreadID), esc(tp.Title), state, tp.ContextTokens/1000, time.Since(tp.LastActive).Round(time.Minute))
	}
	if n == 0 {
		sb.WriteString("none\n")
	}
	if stale {
		sb.WriteString("Handoff topics can't be used while the Orca integration is off: send /close in them.\n")
	}
	var rows [][]telegram.InlineButton
	if b.orca != nil {
		agents, err := b.orca.List(ctx)
		sb.WriteString("\n<b>Orca agents</b>\n")
		if err != nil {
			sb.WriteString("orca: " + esc(err.Error()) + "\n")
		}
		for _, a := range agents {
			title := a.Title
			if title == "" {
				title = a.Workspace
			}
			fmt.Fprintf(&sb, "• %s — %s (%s, %s) <code>%s</code>\n", esc(title), esc(a.State), esc(a.Kind), esc(a.Workspace), esc(a.SessionID))
			if a.Kind == "terminal" && a.Agent == "claude" && b.hand != nil && len(rows) < 8 {
				rows = append(rows, []telegram.InlineButton{{Text: "📲 Hand off: " + truncate(title, 30), CallbackData: "h:" + a.SessionID}})
			}
		}
	}
	var kb *telegram.InlineKeyboard
	if len(rows) > 0 {
		kb = &telegram.InlineKeyboard{InlineKeyboard: rows}
	}
	b.replyHTML(ctx, thread, sb.String(), kb)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func (b *Bot) onCallback(ctx context.Context, q *telegram.CallbackQuery) {
	if q.From.ID != b.cfg.OwnerID {
		b.tg.AnswerCallbackQuery(ctx, q.ID, "Not allowed.")
		return
	}
	kind, rest, _ := strings.Cut(q.Data, ":")
	switch kind {
	case "a":
		b.onApprovalCallback(ctx, q)
		return
	case "b":
		action, th, _ := strings.Cut(rest, ":")
		thread, _ := strconv.Atoi(th)
		if b.handoffTopic(thread) {
			b.tg.AnswerCallbackQuery(ctx, q.ID, "Not available in a handoff topic")
			return
		}
		b.tg.AnswerCallbackQuery(ctx, q.ID, "OK")
		if action == "c" {
			go b.compact(context.WithoutCancel(ctx), thread)
		} else {
			go b.requestRollover(context.WithoutCancel(ctx), thread, "♻️ Starting fresh with a summary.")
		}
		return
	case "k":
		thread, _ := strconv.Atoi(rest)
		b.stopThread(ctx, thread)
		b.tg.AnswerCallbackQuery(ctx, q.ID, "Stopping")
		return
	case "h":
		if b.hand == nil {
			b.tg.AnswerCallbackQuery(ctx, q.ID, "Handoff unavailable")
			return
		}
		thread, err := b.hand.OnOrcaSession(ctx, rest)
		if err != nil {
			b.tg.AnswerCallbackQuery(ctx, q.ID, truncate(err.Error(), 190))
			return
		}
		b.tg.AnswerCallbackQuery(ctx, q.ID, "Handed off")
		b.replyHTML(ctx, 0, fmt.Sprintf("📲 Handed off: <a href=\"%s\">open topic</a>", b.topicLink(thread)), nil)
		return
	case "m", "e":
		th, v, _ := strings.Cut(rest, ":")
		thread, _ := strconv.Atoi(th)
		b.tg.AnswerCallbackQuery(ctx, q.ID, "OK")
		b.setChoice(ctx, thread, map[string]string{"m": "model", "e": "effort"}[kind], v)
		return
	case "s":
		b.onSettingsCallback(ctx, q, rest)
		return
	case "x":
		th, c, _ := strings.Cut(rest, ":")
		thread, _ := strconv.Atoi(th)
		if b.hand != nil {
			b.hand.Off(ctx, thread, c == "1")
		}
		b.tg.AnswerCallbackQuery(ctx, q.ID, "Done")
		return
	}
	b.tg.AnswerCallbackQuery(ctx, q.ID, "")
}
