# Configuration

**File:** `~/.config/tgbridge/config.yaml`, mode 600. `tgbridge init` creates it from [`config.example.yaml`](../config.example.yaml).

**Paths:** `~` is expanded. You can override the file location with `TGBRIDGE_CONFIG`.

**After editing:** run `tgbridge service install`: it re-installs the service and restarts it (on Linux, `systemctl --user restart tgbridge` works too). A typo or invalid value stops the service from starting. `tgbridge doctor` shows the config error; the log has the detail (Linux: `journalctl --user -u tgbridge -n 50`, macOS: `~/Library/Logs/tgbridge.log`).

| Setting | Default | What it does |
|---|---|---|
| `owner_id` | *(required)* | Your Telegram user ID; only this account can use the bot. `tgbridge init` sets it; or find it with `tgbridge whoami` (or `/whoami` once the bot runs). |
| `token_file` | `~/.config/tgbridge/token` | Bot token file. It must be mode 600. Alternatively set `TGBRIDGE_TOKEN`. |
| `default_cwd` | `~` | The folder new sessions start in (`/new <path>` overrides it) |
| `model` | Claude Code's default | `claude --model` for Telegram sessions, for example `sonnet` |
| `claude_bin` | `claude` | The claude binary (it must be on the service's PATH) |
| `orca_enabled` | `false` | Optional [Orca](usage.md#optional-orca-integration) integration: Orca agents in `/sessions`, `/status`, handoff. Leave it off if you don't use Orca. |
| `orca_cli` | `$ORCA_CLI_COMMAND`, else `~/.config/orca/cli/bin/orca` | Orca CLI, used only with `orca_enabled: true`. Never the bare `orca` (on Linux that's the screen reader). |
| `engine.permission_mode` | `ask` | Default mode for new topics: `ask`, `auto` or `full` ([usage](usage.md#permission-modes)) |
| `engine.permission_timeout` | `10m` | An unanswered permission prompt is denied after this |
| `engine.idle_timeout` | `15m` | An idle Claude process is closed after this; the next message resumes it |
| `engine.max_live` | `3` | The most Claude processes at once (conversations are unlimited) |
| `engine.max_age` | `24h` | A topic quiet for longer starts fresh with a summary |
| `context.soft_limit` | `80000` | Tokens at which you're warned, with buttons |
| `context.hard_limit` | `150000` | Tokens at which the conversation starts fresh automatically |
| `draft_interval` | `700ms` | How often the streaming draft refreshes |
| `handoff_permission_timeout` | `10m` (max 10m) | Orca only: after this, a handoff prompt falls back to the Orca terminal |
| `rate_limit_per_min` | `30` | Messages per minute before the bot asks you to slow down |
| `state_dir` | `~/.local/state/tgbridge` | Topics, approvals, audit log |
| `socket_path` | `$XDG_RUNTIME_DIR/tgbridge.sock` | Local socket for the MCP server and hooks |
| `uploads.dir` | `~/.cache/tgbridge/uploads` | Where photos and files you send are saved, one folder per topic. Keep it outside `state_dir`: Claude is denied reading `state_dir`, so it couldn't open them there. |
| `uploads.max_age` | `168h` | Saved files older than this are deleted (checked at start and hourly) |
| `uploads.max_total_mb` | `500` | When saved files exceed this, the oldest are deleted first |
| `updates.mode` | `polling` | How Telegram updates arrive: `polling` (outbound long polling, no open port) or `webhook` ([webhook mode](#webhook-mode-optional)). The other `updates.*` settings are used only in webhook mode. |
| `updates.listen` | `127.0.0.1:8443` | Webhook: local address of tgbridge's plain-HTTP server. Keep it on localhost behind a TLS reverse proxy or relay. |
| `updates.path` | `/telegram` | Webhook: the only path that accepts updates |
| `updates.url` | *(empty)* | Webhook: the public HTTPS URL Telegram posts to. When set, tgbridge registers it with `setWebhook` at start. Leave it empty if a relay registers the webhook itself. |
| `updates.secret_file` | `~/.config/tgbridge/webhook_secret` | Webhook: the secret token file. It must be mode 600. Alternatively set `TGBRIDGE_WEBHOOK_SECRET`. |

**Example:**

```yaml
owner_id: 123456789         # example; use your own from `tgbridge whoami`
token_file: ~/.config/tgbridge/token
default_cwd: ~/
engine:
  permission_mode: auto
```

## Webhook mode (optional)

By default tgbridge fetches updates by long polling, which needs no public URL. In webhook mode Telegram (or a relay) POSTs each update to tgbridge instead. tgbridge serves plain HTTP on `updates.listen`, so it needs something in front of it that has a public HTTPS URL: a reverse proxy, a tunnel, or a webhook relay that forwards requests unchanged.

Run `tgbridge init` (or `tgbridge whoami`) **before** switching: they read updates by polling, which Telegram refuses while a webhook is set.

**1. Create the secret** (on the machine that runs tgbridge):

```sh
(umask 077 && openssl rand -hex 32 | tr -d '\n' > ~/.config/tgbridge/webhook_secret)
```

tgbridge refuses to start in webhook mode unless the secret is 32 to 256 characters of `A-Z a-z 0-9 _ -`.

**2. Configure** `~/.config/tgbridge/config.yaml`:

```yaml
updates:
  mode: webhook
  listen: 127.0.0.1:8443                   # local only; the proxy or relay forwards here
  path: /telegram
  url: https://bot.example.com/telegram    # your public HTTPS URL; leave empty if a relay registers the webhook
```

**3. Point your proxy or relay at tgbridge.** Forward `POST https://bot.example.com/telegram` to `http://127.0.0.1:8443/telegram`, unchanged: same path, the request body, and the `X-Telegram-Bot-Api-Secret-Token` header. Don't add redirects, because Telegram treats a 3xx as a failure. For example, with Caddy:

```
bot.example.com {
	reverse_proxy /telegram 127.0.0.1:8443
}
```

**4. Restart:** `tgbridge service install`. With `updates.url` set, tgbridge calls `setWebhook` with the secret, keeping updates that are already queued. With `updates.url` empty, register the webhook yourself, with the same secret and the same path:

```sh
curl -sS "https://api.telegram.org/bot<your-bot-token>/setWebhook" \
  --data-urlencode "url=https://relay.example.com/<your-relay-path>" \
  --data-urlencode "secret_token@$HOME/.config/tgbridge/webhook_secret"
```

`secret_token@file` makes curl read the secret from the file, so it never appears in the command line or the process list (the file must have no trailing newline, as created in step 1).

**How requests are handled.**
- Only `POST` to exactly `updates.path` is accepted. A missing or wrong secret token gets `401`, a body over 1 MiB gets `413`, and a malformed update gets `400`.
- tgbridge answers `200` only once the bot has taken the update. When it's busy for 25 seconds or shutting down, it answers `503`, and Telegram retries later.
- A retried update that was already taken is answered `200` and not handled twice.

**Switching back to polling.** Set `updates.mode: polling` (or remove the `updates` block) and restart. tgbridge deletes the webhook at start, keeping its queued updates, and polling picks them up. No updates are lost in either direction. A few updates from just before a switch or restart can arrive twice, as they can on any restart.
