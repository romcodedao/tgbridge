// Package handoff mirrors a running Orca terminal Claude session into a Telegram topic and back.
package handoff

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/romcodedao/tgbridge/internal/ipc"
	"github.com/romcodedao/tgbridge/internal/orca"
	"github.com/romcodedao/tgbridge/internal/render"
	"github.com/romcodedao/tgbridge/internal/store"
	"github.com/romcodedao/tgbridge/internal/telegram"
	"github.com/romcodedao/tgbridge/internal/uploads"
)

type Orca interface {
	List(ctx context.Context) ([]orca.Agent, error)
	Terminals(ctx context.Context) ([]orca.Terminal, error)
	Send(ctx context.Context, handle, text string) error
	WaitIdle(ctx context.Context, handle string, timeout time.Duration) (bool, error)
	Interrupt(ctx context.Context, handle string) error
	CloseTerminal(ctx context.Context, handle string) error
}

// AskFunc posts a permission prompt and returns "allow", "session", "deny" or "timeout".
type AskFunc func(ctx context.Context, thread int, title, detail string, timeout time.Duration) string

type Deps struct {
	TG          *telegram.Client
	Store       *store.Store
	Orca        Orca
	Ask         AskFunc
	Owner       int64
	ClaudeHome  string // ~/.claude
	PermTimeout time.Duration
	Poll        time.Duration
	BotUser     string
	StopSettle  time.Duration // wait after the Stop hook for Claude to flush the final transcript lines
	UploadsDir  string        // the topic's Telegram uploads are deleted when its handoff ends
}

type live struct {
	cancel  context.CancelFunc
	queue   []string
	pending bool
	held    time.Time // when the tail last saw the topic's session running
	started time.Time // when this tail started (handoff on, or bridge start)
	warned  bool      // cantFollow posted its notice
}

type Manager struct {
	d     Deps
	mu    sync.Mutex
	ctx   context.Context
	on    map[int]*live // thread -> live handoff
	locks map[int]*sync.Mutex
	wg    sync.WaitGroup // the goroutines Manager starts; tests wait on it before removing their dirs
}

func New(d Deps) *Manager {
	if d.Poll == 0 {
		d.Poll = time.Second
	}
	if d.StopSettle == 0 {
		d.StopSettle = 1500 * time.Millisecond
	}
	return &Manager{d: d, on: map[int]*live{}, ctx: context.Background()}
}

// Start resumes tails for handoffs saved in the store.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	for _, tp := range m.d.Store.Topics() {
		if tp.Kind == store.KindHandoff && !tp.Closed {
			m.startTail(tp.ThreadID)
		}
	}
}

func (m *Manager) startTail(thread int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.on[thread]; l != nil {
		l.cancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.on[thread] = &live{cancel: cancel, started: time.Now()}
	m.wg.Go(func() { m.tail(ctx, thread) })
}

func (m *Manager) findTranscript(sessionID string) string {
	matches, _ := filepath.Glob(filepath.Join(m.d.ClaudeHome, "projects", "*", sessionID+".jsonl"))
	if len(matches) > 0 {
		return matches[0]
	}
	return ""
}

// On starts a handoff for a Claude session running in an Orca terminal.
func (m *Manager) On(ctx context.Context, sessionID, handle, title string) (int, error) {
	if handle == "" {
		return 0, errors.New("not an Orca terminal session (no ORCA_TERMINAL_HANDLE); handoff works only for sessions running inside Orca")
	}
	if sessionID == "" {
		return 0, errors.New("unknown Claude session id")
	}
	if tp, ok := m.d.Store.TopicBySession(sessionID); ok && tp.Kind == store.KindHandoff {
		return tp.ThreadID, nil
	}
	path := m.findTranscript(sessionID)
	var off int64
	if fi, err := os.Stat(path); err == nil {
		off = fi.Size()
	}
	if title == "" {
		title = "Orca session " + sessionID[:min(8, len(sessionID))]
	}
	thread, err := m.d.TG.CreateForumTopic(ctx, m.d.Owner, "📲 "+truncate(title, 60))
	if err != nil {
		return 0, err
	}
	m.d.Store.PutTopic(store.Topic{ThreadID: thread, Kind: store.KindHandoff, Title: title, ClaudeSessionID: sessionID,
		TerminalHandle: handle, TranscriptPath: path, Offset: off, LastActive: time.Now()})
	m.post(ctx, thread, telegram.Paragraph("📲 Handed off. Claude's output from the Orca terminal appears here; what you type here goes to that terminal. Say \"stop notifying Telegram\" there, or send /handoff off here, to end."))
	m.startTail(thread)
	return thread, nil
}

// OnOrcaSession hands off an Orca agent picked from /sessions.
func (m *Manager) OnOrcaSession(ctx context.Context, orcaID string) (int, error) {
	agents, err := m.d.Orca.List(ctx)
	if err != nil {
		return 0, err
	}
	var ag *orca.Agent
	for i := range agents {
		if agents[i].SessionID == orcaID {
			ag = &agents[i]
		}
	}
	if ag == nil || ag.Kind != "terminal" {
		return 0, errors.New("that Orca agent is not a running terminal session")
	}
	terms, err := m.d.Orca.Terminals(ctx)
	if err != nil {
		return 0, err
	}
	var term *orca.Terminal
	for i := range terms {
		if terms[i].TabID+":"+terms[i].LeafID == ag.PaneKey {
			term = &terms[i]
		}
	}
	if term == nil {
		return 0, errors.New("could not find that agent's terminal")
	}
	sid := m.claudeSessionFor(term.WorktreePath)
	if sid == "" {
		return 0, errors.New("could not find the Claude session in that terminal; say \"notify me on Telegram\" inside it instead")
	}
	return m.On(ctx, sid, term.Handle, ag.Title)
}

type sessionFile struct {
	SessionID string `json:"sessionId"`
	Cwd       string `json:"cwd"`
	Kind      string `json:"kind"`
	UpdatedAt int64  `json:"updatedAt"`
}

// liveSessions reads the interactive Claude sessions whose process is alive
// (~/.claude/sessions/<pid>.json). A file left behind by a crashed process is skipped.
func (m *Manager) liveSessions() []sessionFile {
	files, _ := filepath.Glob(filepath.Join(m.d.ClaudeHome, "sessions", "*.json"))
	var out []sessionFile
	for _, f := range files {
		pid, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil || pid <= 0 || !alive(pid) {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		var s sessionFile
		err = json.NewDecoder(io.LimitReader(fh, 64<<10)).Decode(&s)
		fh.Close()
		if err == nil && s.Kind == "interactive" && s.SessionID != "" {
			out = append(out, s)
		}
	}
	return out
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// claudeSessionFor picks the most recently updated interactive Claude session in cwd.
func (m *Manager) claudeSessionFor(cwd string) string {
	best, bestAt := "", int64(-1)
	for _, s := range m.liveSessions() {
		if s.Cwd == cwd && s.UpdatedAt > bestAt {
			best, bestAt = s.SessionID, s.UpdatedAt
		}
	}
	return best
}

type switchState int

const (
	switchUnknown switchState = iota // can't tell: no readable live interactive session file at all
	switchNo                         // the old session still runs, or no interactive session holds the new id: a nested run
	switchYes                        // the handed-off Claude moved to the new session (/clear, /resume)
)

// switched reports whether the handed-off Claude moved from session old to new: a live interactive
// session holds new and none holds old any more. A nested `claude -p` started by the worker inherits
// its terminal handle (and its entrypoint), but no live interactive session file holds its id.
func (m *Manager) switched(old, new string) switchState {
	live := m.liveSessions()
	if len(live) == 0 {
		return switchUnknown // the sessions folder is missing, unreadable or in a format we don't know
	}
	held := false
	for _, s := range live {
		if s.SessionID == old {
			return switchNo
		}
		held = held || s.SessionID == new
	}
	if held {
		return switchYes
	}
	return switchNo // a `claude -p` (or other non-interactive run) started from the terminal
}

// startOffset is the first line of a transcript timestamped at or after since, else its end:
// output from before the switch (a resumed conversation's history) is never posted.
func startOffset(path string, since time.Time) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0 // not written yet: all of it will be new
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var off int64
	for {
		line, err := r.ReadBytes('\n')
		if err != nil { // no complete line after since
			return off
		}
		var e struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if json.Unmarshal(line, &e) == nil && !e.Timestamp.IsZero() && !e.Timestamp.Before(since) {
			return off
		}
		off += int64(len(line))
	}
}

// watchSession notes when the topic's session was last seen running, so a switch found by a later
// hook starts the new transcript from then, however late the tail notices it.
func (m *Manager) watchSession(thread int) {
	tp, ok := m.d.Store.Topic(thread)
	if !ok || tp.Closed {
		return
	}
	t0 := time.Now() // before reading: the session was running at least until t0
	if !slices.ContainsFunc(m.liveSessions(), func(s sessionFile) bool { return s.SessionID == tp.ClaudeSessionID }) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.on[thread]; l != nil {
		l.held = t0
	}
}

func (m *Manager) tailStart(thread int) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.on[thread]; l != nil {
		return l.started
	}
	return time.Now()
}

func (m *Manager) lastHeld(thread int) time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if l := m.on[thread]; l != nil {
		return l.held
	}
	return time.Time{}
}

// cantFollow tells the topic, once per handoff, that its terminal moved to a session tgbridge can't confirm.
func (m *Manager) cantFollow(ctx context.Context, thread int) {
	m.mu.Lock()
	l := m.on[thread]
	if l == nil || l.warned {
		m.mu.Unlock()
		return
	}
	l.warned = true
	m.mu.Unlock()
	log.Printf("handoff topic %d: the terminal runs a Claude session that can't be confirmed as the handed-off one; not following it", thread)
	m.post(ctx, thread, telegram.Paragraph("⚠️ The Orca terminal moved to another Claude session, and tgbridge can't follow it here: it could not confirm the switch from Claude's session files. Send /handoff off, then hand the session off again from /sessions."))
}

// Off ends the handoff of thread; closeTerminal also closes the Orca terminal.
func (m *Manager) Off(ctx context.Context, thread int, closeTerminal bool) error {
	m.mu.Lock()
	if l := m.on[thread]; l != nil {
		l.cancel()
		delete(m.on, thread)
	}
	m.mu.Unlock()
	tp, ok := m.d.Store.UpdateTopic(thread, func(t *store.Topic) { t.Closed = true })
	if !ok {
		return errors.New("no such handoff")
	}
	if m.d.UploadsDir != "" {
		// shortcut: not serialized with the bot's saves; a save racing an ending handoff just fails
		if err := uploads.Remove(m.d.UploadsDir, thread); err != nil {
			log.Printf("uploads remove: %v", err)
		}
	}
	msg := "✅ Handoff stopped. The session keeps running in Orca."
	if closeTerminal && tp.TerminalHandle != "" {
		if err := m.d.Orca.CloseTerminal(ctx, tp.TerminalHandle); err != nil {
			msg = "Handoff stopped, but closing the terminal failed: " + err.Error()
		} else {
			msg = "✅ Handoff stopped and the Orca terminal closed."
		}
	}
	m.post(ctx, thread, telegram.Paragraph(msg))
	m.d.TG.MarkTopicClosed(ctx, m.d.Owner, thread, tp.Title)
	return nil
}

func (m *Manager) pending(thread int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.on[thread]
	return l != nil && l.pending
}

// Input types text into the handed-off terminal when it is safe, else queues it until the turn ends.
func (m *Manager) Input(ctx context.Context, thread int, text string) string {
	tp, ok := m.d.Store.Topic(thread)
	if !ok || tp.Closed {
		return "This handoff has ended."
	}
	text = clean(text)
	if strings.TrimSpace(text) == "" {
		return "Nothing to send."
	}
	if isSlash(text) {
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		if strings.Contains(text, "\n") {
			return "A slash command must be one line; nothing was sent."
		}
	}
	m.mu.Lock()
	l := m.on[thread]
	if l == nil {
		m.mu.Unlock()
		return "This handoff is not active."
	}
	if l.pending || len(l.queue) > 0 {
		l.queue = append(l.queue, text)
		m.mu.Unlock()
		return "⏳ queued: Claude is waiting on a permission prompt or busy; it is sent when the turn ends."
	}
	m.mu.Unlock()
	if idle, _ := m.d.Orca.WaitIdle(ctx, tp.TerminalHandle, 2*time.Second); !idle {
		m.mu.Lock()
		l.queue = append(l.queue, text)
		m.mu.Unlock()
		return "⏳ queued: Claude is working; it is sent when this turn ends."
	}
	if err := m.d.Orca.Send(ctx, tp.TerminalHandle, text); err != nil {
		return "Could not type into the terminal: " + err.Error()
	}
	return ""
}

// Interrupt presses Esc in the handed-off terminal, like at the desk.
func (m *Manager) Interrupt(ctx context.Context, thread int) string {
	tp, ok := m.d.Store.Topic(thread)
	if !ok || tp.Closed {
		return "This handoff has ended."
	}
	if err := m.d.Orca.Interrupt(ctx, tp.TerminalHandle); err != nil {
		return "Could not interrupt the terminal: " + err.Error()
	}
	return "⏹ Sent Esc to the Orca terminal."
}

func isSlash(s string) bool { return strings.HasPrefix(strings.TrimLeftFunc(s, unicode.IsSpace), "/") }

// clean drops control and invisible characters (except newline and tab) so Telegram text can't drive
// the terminal or hide what it says: Cc (C0, DEL, C1), Cf (zero-width, bidi, BOM, tag characters…;
// ZWJ and ZWNJ are kept), line and paragraph separators, and invalid UTF-8.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && r != 0x200c && r != 0x200d && // ZWNJ/ZWJ: joined emoji, Persian and Indic text
			(unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) || r == utf8.RuneError) {
			return -1
		}
		return r
	}, s)
}

// groups joins runs of plain messages; each slash command is typed on its own so it stays a command.
func groups(q []string) []string {
	var out []string
	plain := false
	for _, s := range q {
		if plain && !isSlash(s) {
			out[len(out)-1] += "\n\n" + s
			continue
		}
		out, plain = append(out, s), !isSlash(s)
	}
	return out
}

func (m *Manager) flushQueue(ctx context.Context, thread int) {
	tp, _ := m.d.Store.Topic(thread)
	m.mu.Lock()
	l := m.on[thread]
	if l == nil || len(l.queue) == 0 || l.pending {
		m.mu.Unlock()
		return
	}
	gs := groups(l.queue)
	l.queue = nil
	m.mu.Unlock()
	m.wg.Go(func() {
		for i, text := range gs {
			time.Sleep(500 * time.Millisecond) // let the TUI return to its prompt (after Stop, or after the previous command)
			if i > 0 {
				if idle, _ := m.d.Orca.WaitIdle(ctx, tp.TerminalHandle, 5*time.Minute); !idle {
					m.mu.Lock()
					if l := m.on[thread]; l != nil {
						l.queue = append(slices.Clone(gs[i:]), l.queue...)
					}
					m.mu.Unlock()
					return
				}
			}
			m.mu.Lock()
			active := m.on[thread] == l
			m.mu.Unlock()
			if !active {
				return
			}
			if err := m.d.Orca.Send(ctx, tp.TerminalHandle, text); err != nil {
				m.post(ctx, thread, telegram.Paragraph("Could not type the queued message: "+err.Error()))
				return
			}
		}
	})
}

// topicFor finds the open handoff for r: by Claude session id, else by Orca terminal, because /clear
// in the terminal starts a new session. Only hooks rebind the topic to the new session: they carry
// Claude's own session id, while an MCP server's may be stale.
func (m *Manager) topicFor(ctx context.Context, r ipc.Request, transcript string) (store.Topic, bool) {
	if tp, ok := m.d.Store.TopicBySession(r.SessionID); ok && tp.Kind == store.KindHandoff {
		return tp, true
	}
	if r.TerminalHandle == "" {
		return store.Topic{}, false
	}
	for _, tp := range m.d.Store.Topics() {
		if tp.Kind != store.KindHandoff || tp.Closed || tp.TerminalHandle != r.TerminalHandle {
			continue
		}
		if !strings.HasPrefix(r.Op, "hook.") || r.SessionID == "" {
			return tp, true
		}
		if transcript == "" {
			transcript = m.findTranscript(r.SessionID)
		}
		switch m.switched(tp.ClaudeSessionID, r.SessionID) {
		case switchNo:
			return store.Topic{}, false // a nested or unrelated session sharing the terminal
		case switchUnknown:
			m.cantFollow(context.WithoutCancel(ctx), tp.ThreadID)
			return store.Topic{}, false
		}
		since := m.lastHeld(tp.ThreadID)
		if since.IsZero() { // never seen running (restart, or /clear before the first poll): all since the tail started
			since = m.tailStart(tp.ThreadID)
		}
		l := m.threadLock(tp.ThreadID) // drain must not write the old file's offset after the switch
		l.Lock()
		off := startOffset(transcript, since)
		tp, ok := m.d.Store.UpdateTopic(tp.ThreadID, func(t *store.Topic) {
			t.ClaudeSessionID, t.TranscriptPath, t.Offset = r.SessionID, transcript, off
		})
		l.Unlock()
		return tp, ok
	}
	return store.Topic{}, false
}

// Handle serves the handoff/status MCP ops and hook events.
func (m *Manager) Handle(ctx context.Context, r ipc.Request) ipc.Response {
	switch r.Op {
	case "handoff":
		var a struct {
			State string `json:"state"`
		}
		json.Unmarshal(r.Args, &a)
		if a.State == "off" {
			tp, ok := m.topicFor(ctx, r, "")
			if !ok {
				return ipc.Response{Text: "This session was not handed off."}
			}
			m.Off(ctx, tp.ThreadID, false)
			return ipc.Response{Text: "Stopped sending this session to Telegram."}
		}
		tp, ok := m.topicFor(ctx, r, "") // the same terminal after /clear keeps its topic
		thread := tp.ThreadID
		if !ok {
			var err error
			if thread, err = m.On(ctx, r.SessionID, r.TerminalHandle, ""); err != nil {
				return ipc.Response{Error: err.Error()}
			}
		}
		return ipc.Response{Text: fmt.Sprintf("Handed off to Telegram (topic %s). Keep working; output and permission prompts go to the owner's phone.", m.link(thread))}
	case "status":
		if tp, ok := m.topicFor(ctx, r, ""); ok {
			return ipc.Response{Text: "Handed off to Telegram: " + m.link(tp.ThreadID)}
		}
		return ipc.Response{Text: "Not handed off."}
	}
	var p struct {
		Message        string          `json:"message"`
		ToolName       string          `json:"tool_name"`
		ToolInput      json.RawMessage `json:"tool_input"`
		TranscriptPath string          `json:"transcript_path"`
	}
	json.Unmarshal(r.Args, &p)
	tp, ok := m.topicFor(ctx, r, p.TranscriptPath)
	if !ok {
		return ipc.Response{} // not handed off: hooks are no-ops
	}
	if p.TranscriptPath != "" && p.TranscriptPath != tp.TranscriptPath {
		m.d.Store.UpdateTopic(tp.ThreadID, func(t *store.Topic) { t.TranscriptPath = p.TranscriptPath })
	}
	switch r.Op {
	case "hook.Stop":
		m.wg.Go(func() { // the hook returns at once; Claude writes the last lines after it
			time.Sleep(m.d.StopSettle)
			bctx := context.WithoutCancel(ctx)
			m.drain(bctx, tp.ThreadID)
			if cur, ok := m.d.Store.Topic(tp.ThreadID); !ok || cur.Closed {
				return
			}
			m.post(bctx, tp.ThreadID, telegram.Paragraph("✅ turn done"))
			m.flushQueue(bctx, tp.ThreadID)
		})
	case "hook.Notification":
		msg := p.Message
		if msg == "" {
			msg = "Claude needs your attention."
		}
		m.post(ctx, tp.ThreadID, telegram.Paragraph("🔔 "+msg))
	case "hook.PermissionRequest":
		return m.permission(ctx, tp.ThreadID, p.ToolName, p.ToolInput)
	}
	return ipc.Response{}
}

func (m *Manager) permission(ctx context.Context, thread int, tool string, input json.RawMessage) ipc.Response {
	m.mu.Lock()
	if l := m.on[thread]; l != nil {
		l.pending = true
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		if l := m.on[thread]; l != nil {
			l.pending = false
		}
		m.mu.Unlock()
	}()
	m.drain(ctx, thread)
	detail, hidden, fits := render.ApprovalDetail(tool, input)
	if hidden {
		detail = "⚠️ contains hidden or right-to-left characters (hidden ones shown as <U+…>); read carefully\n" + detail
	}
	if !fits { // too long to review on a phone: the terminal prompt decides
		m.post(ctx, thread, telegram.Paragraph("🔐 Claude wants to use "+tool+", but the request is too long to review here. Answer it in the Orca terminal."))
		return ipc.Response{}
	}
	d := m.d.Ask(ctx, thread, "Claude (Orca terminal) wants to use "+tool, detail, m.d.PermTimeout)
	var beh map[string]any
	switch d {
	case "allow", "session":
		beh = map[string]any{"behavior": "allow"}
	case "deny":
		beh = map[string]any{"behavior": "deny", "message": "The owner denied this on Telegram."}
	default:
		return ipc.Response{} // no decision: the normal terminal prompt appears
	}
	out, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": beh}})
	return ipc.Response{Output: out}
}

func (m *Manager) link(thread int) string {
	if m.d.BotUser == "" {
		return fmt.Sprint(thread)
	}
	return fmt.Sprintf("https://t.me/%s/%d", m.d.BotUser, thread)
}

func (m *Manager) post(ctx context.Context, thread int, blocks ...telegram.Block) {
	if _, err := m.d.TG.SendRichMessage(ctx, m.d.Owner, thread, telegram.RichMessage{Blocks: blocks}, nil); err != nil {
		log.Printf("handoff post: %v", err)
	}
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
