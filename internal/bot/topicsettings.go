package bot

import (
	"errors"
	"slices"
	"time"

	"github.com/romcodedao/tgbridge/internal/config"
	"github.com/romcodedao/tgbridge/internal/store"
)

// Source says where a resolved setting comes from.
type Source string

const (
	SourceTopic   Source = "topic"
	SourceGeneral Source = "General default"
	SourceConfig  Source = "config"
	SourceClaude  Source = "Claude's default"
)

type Value struct {
	Value  string
	Source Source
}

// TopicSettings is one topic's settings and state, for the /settings panel.
type TopicSettings struct {
	Thread        int
	Kind          string // "" when the topic is unknown
	Title, Cwd    string
	Mode          Value
	Model, Effort Value
	ContextTokens int
	State         string // working | idle | asleep
}

// BridgeStatus is the bridge-wide view; Mode/Model/Effort are the defaults for topics without their own choice.
type BridgeStatus struct {
	Version       string
	Uptime        time.Duration
	Transport     string
	Orca          bool
	OpenSessions  int
	Running       int
	Mode          Value
	Model, Effort Value
}

func (b *Bot) modeValue(tp store.Topic) Value {
	if tp.Mode != "" {
		return Value{tp.Mode, SourceTopic}
	}
	return Value{b.cfg.Engine.PermissionMode, SourceConfig}
}

func (b *Bot) modelValue(tp store.Topic) Value {
	if tp.Model != "" {
		return Value{tp.Model, SourceTopic}
	}
	if m := b.st.Defaults().Model; m != "" {
		return Value{m, SourceGeneral}
	}
	if b.cfg.Model != "" {
		return Value{b.cfg.Model, SourceConfig}
	}
	return Value{"", SourceClaude}
}

func (b *Bot) effortValue(tp store.Topic) Value {
	if tp.Effort != "" {
		return Value{tp.Effort, SourceTopic}
	}
	if e := b.st.Defaults().Effort; e != "" {
		return Value{e, SourceGeneral}
	}
	return Value{"", SourceClaude}
}

func (b *Bot) runState(thread int) string {
	switch {
	case b.mgr.Busy(key(thread)):
		return "working"
	case !b.mgr.Live(key(thread)):
		return "asleep"
	}
	return "idle"
}

func (b *Bot) Settings(thread int) TopicSettings {
	tp, _ := b.st.Topic(thread)
	return TopicSettings{Thread: thread, Kind: tp.Kind, Title: tp.Title, Cwd: tp.Cwd, Mode: b.modeValue(tp), Model: b.modelValue(tp),
		Effort: b.effortValue(tp), ContextTokens: tp.ContextTokens, State: b.runState(thread)}
}

func (b *Bot) BridgeStatus() BridgeStatus {
	s := BridgeStatus{Version: b.version, Uptime: time.Since(b.started), Transport: "long polling", Orca: b.orca != nil}
	if b.cfg.Updates.Mode == "webhook" {
		s.Transport = "webhook"
	}
	if s.Version == "" {
		s.Version = "dev"
	}
	for _, tp := range b.st.Topics() {
		if !tp.Closed {
			s.OpenSessions++
			if b.mgr.Live(key(tp.ThreadID)) {
				s.Running++
			}
		}
	}
	none := store.Topic{}
	s.Mode, s.Model, s.Effort = b.modeValue(none), b.modelValue(none), b.effortValue(none)
	return s
}

// The texts are shown to the owner as-is (button popups).
var ErrBusy, ErrNotSession, ErrBadValue = errors.New("Claude is still working"), errors.New("not a session topic"), errors.New("invalid value") //nolint:staticcheck // ST1005: user-facing text, "Claude" is a name

// SetSetting is the one write path for /mode, /model, /effort and the settings panel.
// key is "mode", "model" or "effort"; thread 0 sets the General default (model/effort only); "default" clears.
func (b *Bot) SetSetting(thread int, what, value string) error {
	var opts []string
	switch what {
	case "mode":
		if _, ok := config.PermissionModes[value]; !ok {
			return ErrBadValue
		}
	case "model", "effort":
		opts = models
		if what == "effort" {
			opts = efforts
		}
		if value != "default" && !slices.Contains(opts, value) {
			return ErrBadValue
		}
	default:
		return ErrBadValue
	}
	if thread == 0 {
		if what == "mode" {
			return ErrNotSession
		}
		d := b.st.Defaults()
		v := value
		if v == "default" {
			v = ""
		}
		if what == "model" {
			d.Model = v
		} else {
			d.Effort = v
		}
		if err := b.st.SetDefaults(d); err != nil {
			return err
		}
		b.audit.Log(what, map[string]any{"thread": 0, what: value})
		return nil
	}
	tp, ok := b.st.Topic(thread)
	if !ok || tp.Kind != store.KindEngine {
		return ErrNotSession
	}
	if b.mgr.Busy(key(thread)) {
		return ErrBusy
	}
	switch what {
	case "mode":
		b.st.UpdateTopic(thread, func(t *store.Topic) { t.Mode = value })
		if b.mode(tp) != value {
			b.mgr.Close(key(thread)) // the next message resumes the same conversation with the new mode
		}
	case "model":
		b.applyChoice(thread, value, "")
	default:
		b.applyChoice(thread, "", value)
	}
	b.audit.Log(what, map[string]any{"thread": thread, what: value})
	return nil
}
