# Changelog

## [0.2.0](https://github.com/romcodedao/tgbridge/compare/v0.1.0...v0.2.0) (2026-12-03)


### Features

* add opt-in webhook mode beside long polling ([#24](https://github.com/romcodedao/tgbridge/issues/24)) ([cbb2a27](https://github.com/romcodedao/tgbridge/commit/cbb2a27ad3d62fa9b202730f5589469c5520dce4))
* **bot:** add /settings panel with topic and bridge status ([#22](https://github.com/romcodedao/tgbridge/issues/22)) ([18bae1c](https://github.com/romcodedao/tgbridge/commit/18bae1cdd4af642384d996328923b5d41f55fbcb))
* **bot:** per-topic model and effort (/model, /effort, [@model](https://github.com/model):effort prefix) ([#17](https://github.com/romcodedao/tgbridge/issues/17)) ([a279388](https://github.com/romcodedao/tgbridge/commit/a2793881b53c8d822f49e8e8b1c5af1f7cd92627))
* **bot:** register commands in Telegram's command menu ([#21](https://github.com/romcodedao/tgbridge/issues/21)) ([0c8c04d](https://github.com/romcodedao/tgbridge/commit/0c8c04d10c82b90667c8eda35963110bf30acc63))


### Bug Fixes

* **handoff:** keep the first reply after /clear and quiet the follow notice ([#26](https://github.com/romcodedao/tgbridge/issues/26)) ([efbff40](https://github.com/romcodedao/tgbridge/commit/efbff403eba3b282bddb35831aea82924034d3cc))
* **handoff:** send slash commands in handoff topics to the Orca terminal ([#25](https://github.com/romcodedao/tgbridge/issues/25)) ([cf4a273](https://github.com/romcodedao/tgbridge/commit/cf4a27398bff5befd8b2b559a85824308e394f96))


### Documentation

* fix README badges ([#14](https://github.com/romcodedao/tgbridge/issues/14)) ([0fc809b](https://github.com/romcodedao/tgbridge/commit/0fc809bc3ae07bac524482be92365e8a943caf3b))

## 0.1.0 (2026-11-25)

First public release.

### Features

* Drive Claude Code sessions from Telegram: one forum topic per session, streaming replies, permission prompts as buttons, `/new`, `/stop`, `/sessions`, `/status` and more.
* Send photos and files to Claude from Telegram, with a retention policy for uploads.
* One-command install (`install.sh`, https-only with SHA-256 check) and `go install` support.
* `tgbridge init` setup wizard: checks Claude Code is installed and logged in, validates the bot token, confirms the owner account and installs the background service, then prints a summary with fixes for anything that fails.
* `tgbridge doctor`, `tgbridge service install|uninstall|status` (systemd on Linux, launchd on macOS) and `tgbridge uninstall` (`--dry-run`, `--purge`).
* Optional Orca handoff integration, off by default (`orca_enabled: true`).

### Releases

* Linux and macOS binaries (amd64, arm64) with SHA-256 checksums and GitHub build provenance attestations (`gh attestation verify`).
