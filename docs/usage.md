# Using the bot

## Sessions and topics

- A message in **General** starts a new Claude session in its own topic.
- A message in a topic continues that topic's conversation.
- A topic you create yourself in Telegram also starts a session.
- Each reply streams live: a thinking block, a checklist of tool calls, and the answer, with a ⏹ stop button. The final message keeps the thinking and tool calls collapsed. Its footer shows `ctx 64k · 2m14s · $0.12` (context size, time, cost).
- Pasting or forwarding an alert works: forwarded text is passed to Claude as data, not instructions.

## Photos and files

- Send a photo or a file (with or without a caption) in General or a topic. The bot saves it and tells Claude its path, so Claude can read it. The caption is the message.
- Up to **20 MB** (the Telegram bot limit). Voice, video, audio and stickers aren't supported.
- An album sent in General goes into one topic.
- Files named like `*.pem`, `*.key` or `.env*` are saved, but Claude's secret-file rules stop it reading them.
- Saved files are deleted after 7 days, when they pass 500 MB in total (oldest first), and on `/close` or `/reset` in their topic. See `uploads.*` in [configuration](configuration.md).

## Commands

| Command | Does |
|---|---|
| *(message in General)* | New session in a new topic |
| *(message in a topic)* | Continue that session |
| `/new [path] <task>` | New session, optionally in a folder (`/new ~/src/app fix the build`) |
| `/sessions` | Telegram sessions (and, with Orca on, Orca agents with 📲 Hand off buttons) |
| `/settings`, `/status` | This topic's settings and the bridge status, with buttons to change mode, model and effort |
| `/status <orca-session-id>` | Orca only: last messages of an Orca agent |
| `/stop` | Interrupt the running turn (same as the ⏹ button) |
| `/reset`, `/clear` | Fresh conversation in this topic |
| `/compact` | Shrink this conversation's context (only when Claude is idle) |
| `/mode ask\|auto\|full` | How much Claude may do without asking, for this topic |
| `/model [opus\|sonnet\|haiku\|default]` | Model for this topic (in General: the default for all topics) |
| `/effort [low\|medium\|high\|default]` | Effort for this topic (in General: the default for all topics) |
| `/close`, `/exit` | End this session; the topic is renamed 🔒 |
| `/handoff off` | Orca only: stop forwarding a handed-off Orca session |
| `/whoami` | Your Telegram user ID |
| `/help` | This list |

The same commands appear in Telegram's **/** menu; tgbridge registers them at startup (Orca commands only when `orca_enabled` is on).

Any other `/command` is sent to Claude as a message. Skill commands work. Menu-style commands that need Claude's interactive screen (`/config`) don't.

## Model and effort

- Precedence: the topic's choice, then the General default (`/model` or `/effort` sent in General; it applies to every topic that has not chosen its own and takes effect at a topic's next Claude start), then `model` in config.yaml, then Claude's default.
- `/model` or `/effort` with no argument shows buttons. `default` clears the choice.
- Prefix a message: `@sonnet:medium fix the build`, `@haiku`, `@:high think harder`, `/new @sonnet ~/src/app task`. In General or `/new` it starts the session on that choice; in a topic it changes the topic, and any text after it is sent.
- An unknown prefix (`@bob`, `@sonnet:max`) stays in the text. A prefix is refused while Claude is working.
- In a handoff topic the prefix is not parsed: it goes to the Orca session as text.
- Changing restarts the topic's Claude and resumes the same conversation. `~/.claude/settings.json` is never changed.

## Permission modes

| Mode | What asks you on Telegram |
|---|---|
| `ask` | Everything except read-only tools (Read, Grep, Glob, `git status`, `ls`, and with Orca on, read-only `orca` status commands) |
| `auto` | Only what Claude Code's auto mode considers risky |
| `full` | Nothing (`bypassPermissions`) |

- **Default for new topics:** `engine.permission_mode` in config (see [configuration](configuration.md)).
- **One topic:** `/mode auto`. The topic's next message resumes the same conversation in the new mode.
- **Prompt buttons:** **Allow**, **Allow for session** and **Deny**.
  - "Allow for session" covers only that exact command (Bash), that exact file (Edit/Write), that website (WebFetch), or that exact call (other tools).
  - An unanswered prompt is denied after `engine.permission_timeout` (10 min).
  - A ⚠️ on a prompt means it contains hidden or right-to-left characters. Read it carefully.

## Optional: Orca integration

Orca is a multi-agent IDE. tgbridge works without it. If you use Orca, set `orca_enabled: true` in the config and restart: `/sessions` then lists Orca agents, `/status` reads one, and you can hand a running Orca Claude session off to Telegram.

### Handing off an Orca session

Needs `orca_enabled: true`, `tgbridge hooks install` once, then a **new** Orca Claude session.

1. Inside the Orca session, say **"notify me on Telegram"**, or tap 📲 in `/sessions`. A 📲 topic opens.
2. Claude's output appears in that topic. What you type there goes into the terminal when Claude is idle; while it works, your message is queued.
   - Claude's own slash commands (`/compact`, `/clear`, `/model opus`, custom ones…) are typed into the terminal too, one line each. `/stop` presses Esc there. `/model` and `/effort` need a value, since Claude's picker can't be shown in Telegram. tgbridge keeps `/handoff`, `/close`, `/exit`, `/help`, `/whoami`, `/sessions`, `/status`, `/settings` and `/new`.
   - After `/clear` or `/resume` in the terminal, the topic follows the new conversation from Claude's next hook (end of turn, notification or permission prompt). Only output from after the switch is posted, so a resumed conversation's earlier messages are not posted again. A `claude -p` that the session starts itself is never forwarded.
   - tgbridge confirms the switch from Claude Code's running-session files (`~/.claude/sessions/<pid>.json`): the terminal's interactive Claude must now hold the new session and no live process the old one. A hook from a session that no running interactive Claude holds is a nested run and is ignored without a message. If it can't confirm the switch at all (the folder is missing, unreadable or its format changed), the topic stops following that terminal and posts one ⚠️ notice per handoff. Send `/handoff off`, then hand the session off again from `/sessions`.
3. Permission prompts appear as buttons. Unanswered after 10 min, the prompt goes back to the terminal.
4. To end it, say **"stop notifying Telegram"** in the session, or send `/handoff off` in the topic.

## Context limits

Long conversations cost more and answer worse, so tgbridge keeps them small:
- At **80k** tokens you get **[Compact]** and **[Start fresh with summary]** buttons.
- At **150k** tokens the conversation starts fresh automatically, carrying a summary. Messages you send meanwhile are kept.
- A topic quiet for **24 h** also starts fresh with a summary.
- An idle Claude process closes after **15 min**. Your next message resumes the conversation.
- At most **3** Claude processes run at once. Others wait, with buttons to stop a running one.

All of these are settings: see [configuration](configuration.md).

## Settings panel

`/settings` (or `/status` with no argument) shows one message with this topic's folder, mode, model, effort, context size and whether Claude is working, then the bridge's version, uptime, open and running sessions and its defaults. Each value says where it comes from: `topic` (set here), `General default`, `config` (config.yaml) or `Claude's default`.

Buttons under the panel change mode, model and effort for the topic and update the panel in place; `default` clears the topic's own choice. In General the buttons set the model and effort default for topics without their own choice, and there are no mode buttons (mode comes from config.yaml). While Claude is working in a topic, a button only shows a popup and changes nothing: press it again when the turn finishes.
