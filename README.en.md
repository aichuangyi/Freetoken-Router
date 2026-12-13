# FreeToken Router - Free LLM Aggregation Gateway

[中文](README.md) | English · [Configuration reference](docs/CONFIG.md) · [Stats and probes](docs/OPERATIONS.md) · [Build and test](docs/BUILD.md) · version history in [CHANGELOG.md](CHANGELOG.md)

Portable single-file exe, unzip and run. Double-click `FreeTokenRouter.exe` to open a **standalone desktop window** (WebView2 engine, no browser address bar). It runs a local OpenAI-compatible service (default `127.0.0.1:34567`) that aggregates the keys of several free channels and routes requests across them.

## Quick start

1. **Edit `dist/config.json`** (or fill things in on the **Models** page), giving the built-in providers an API Key
2. **Double-click `dist/FreeTokenRouter.exe`** — it opens a standalone desktop window (run `build.bat` first if the exe is missing)
3. In your client (Cherry Studio, NextChat, …) fill in only three things: any name, the address `http://127.0.0.1:34567/v1`, and the model `freetoken-auto` (the only one listed)

When `auth_token` is empty, the client's API Key can be anything. Once it is set, put that token into the client's "API Key" field — the client sends the header for you.

## The window

Double-clicking opens a standalone desktop window (WebView2 engine) with no address bar; the taskbar entry is FreeToken Router. Five tabs on the left:

| Tab | What it does |
|---|---|
| Console | Total requests, requests today, enabled channels; enabled channels are ranked by total requests and show model count, success rate, first-token latency, requests today and share (disabled channels are hidden) |
| Models | Provider list on the left, that provider's model list on the right with measured TTFT / TPS and failure counts. On narrow windows the list collapses to a rail and tables wrap; the config pane always stays beside the list (never drops below it), and at very narrow widths (≤520px) the list becomes a row of pills on top. No horizontal scrollbar at any width |
| Chat | Pick the gateway model `freetoken-auto` (chosen by model family) or a concrete model and send a message; shows the channel actually used, the latency and the response; supports streaming |
| Logs | Tail of `freetoken-router.log` (last 300 lines), with optional 2-second auto refresh |
| Settings | Add, remove and edit providers, API Keys and model lists; choose the interface language (Chinese / English) and theme (dark / light); enter the admin password when accessing remotely (stored in this browser only); saving hot-reloads immediately (port changes need a restart). Quota limits (`rpm/rpd/tpm/tpd`) are not in the UI — edit `config.json` when you need them |

The window needs the system WebView2 runtime (Windows 10/11 normally ships it with Edge). When it is missing, the app falls back to the system browser and everything still works. Closing the window keeps the program in the system tray: click the icon to show the window, right-click it for Open window / Quit; minimizing shrinks to the task bar (Windows default). Auto-start on boot is the "随系统开机启动" checkbox in Settings (on by default; written to the registry, visible and disable-able in Task Manager; if Windows disables it there, Windows wins). Set `"open_browser": false` in `config.json` to run without a window. The program icon is embedded in the exe; see [docs/BUILD.md](docs/BUILD.md) if you want to change it.

## Routing: family first, three layers

Set the client's `model` to **`freetoken-auto`** (the only model listed by `/v1/models`). The same model is spelled differently by different providers (`deepseek-ai/DeepSeek-V3`, `DeepSeek-V4.1`, …); the gateway first normalizes them into one **model family**, then picks a path through three priority layers:

1. **Family first (L1)**: the default order of families is capability order → built-in capability tiers (flagship / workhorse / lite) → families unknown to the table at the back. Once you override the order as a whole on the **Models** page (`model_priority`), your list wins outright. The capability list is a tuning default from the author's own channels, not a universal ranking; overriding it opts out.
2. **Provider order (L2)**: within a family that several providers serve, the `channels` array in `config.json` decides which one is actually used: **the topmost provider is tried first**, falling back only when quota runs out, after repeated failures put the provider into cooldown, or when the request does not fit. A single request tries at most 3 candidates with an overall 45-second budget; once it is exceeded the gateway stops switching and returns the last error.
3. **Model order inside a channel (L3)**: within one provider, models are picked from measured data: ones with enough request samples rank first, then **error rate beats speed and load** (a steady-but-slow model must not lose to a fast-but-flaky one), ties on error rate spread by load, and only then first token; models without enough samples keep their config order at the back (cold start). All measured, nothing to fill in.

Setting `model` to `auto` (or leaving it empty) behaves the same. You can also name a concrete model (e.g. `deepseek-ai/DeepSeek-V3`); the gateway then looks for a channel that serves it.

Families are reordered as a whole on the **Models** page (▲▼ per row, 📌 to pin, effective on save); once you expand a family that has ≥2 models, you can also reorder the models inside it.
## Configuration (summary)

- The config file is `dist/config.json`, and what the **Models** page saves is exactly it; changes take effect within about a second (providers, keys, quotas), while port and listen-address changes need a restart
- `auth_token` is the client token (empty means `/v1/*` is not authenticated); `admin_token` only covers `/api/*` and cannot stand in for `auth_token`
- Exposing the service on the LAN by setting `listen` to `0.0.0.0` **requires `auth_token`** — without one the program refuses to start and says why
- One `api_key` per provider is all you need; `${ENV_VAR}` placeholders are supported. **The full field reference, the built-in provider list, context-window handling and the retry policy are in [docs/CONFIG.md](docs/CONFIG.md)**

## Health probes

On startup the gateway sends one tiny real request (`max_tokens: 16`, prompt `ping`) to every model of every enabled provider, answering "are these channels usable today". The UI does not show probe results; they travel through the API only: `GET /api/probe` for the latest results, `POST /api/probe` to re-check immediately. Optional settings (the `probe` section of the `config.json` root object; every field may be omitted — this is a fragment, not a whole file):

```json
{
  "probe": {
    "enabled": true,
    "timeout_sec": 12,
    "max_tokens": 16
  }
}
```

Set `"enabled"` to `false` if you do not want the program sending probe requests. Full details in [docs/OPERATIONS.md](docs/OPERATIONS.md).

## Auto-update

Five seconds after startup the gateway checks the latest release of [aichuangyi/Freetoken-Router](https://github.com/aichuangyi/Freetoken-Router) on GitHub (`FTR_UPDATE_API` can point the check elsewhere, for testing only). Before an automatic update a dialog announces the new version: OK updates and restarts now to run the new version; Cancel skips this run while the update package is downloaded in the background, and the next startup swaps it in before the window opens — you open straight onto the new version, with no "run the old one first, then restart later" (and no asking again); manual "Update now" does not ask. When a newer version is found it downloads the release package, takes `FreeTokenRouter.exe` out of it, replaces the running program and restarts: `config.json` and the statistics stay where they are, so an upgrade never needs reconfiguring. The Settings page has the current/latest versions, manual "Check / Update now", and the "Update automatically on startup" switch.

The downloaded package is verified twice — the byte count must match what GitHub reports (blocks proxy error pages), and when GitHub also reports a SHA256 digest it is verified byte-for-byte (blocks same-length substitution); the zip must really contain `FreeTokenRouter.exe` as a PE image. The old file is kept as `.old` before replacement, and if the new version misbehaves, rename `FreeTokenRouter.exe.old` back to `FreeTokenRouter.exe` to restore the old version (the old process has already exited; restart manually). Self-replacing the exe may trigger antivirus false positives — add trust; the program contains no malicious code.

## Known limitations

- Port and listen-address changes need a restart (channel configuration hot-reloads)
- Streaming now waits for the first frame that actually contains content before writing response headers (a first frame carrying only the role, or an upstream that answers with a JSON error, still fails over), but once bytes are written the provider cannot be changed
- Probes only run once at startup and are not re-swept automatically; on a long-running instance the results go stale (use `GET /api/probe`, or `POST /api/probe` to re-check)

## Not implemented yet

- [ ] Support `/v1/embeddings` and similar endpoints
- [ ] Cross-compile for Linux and macOS
- [ ] One-click config export/import (today you either edit `config.json` or save from the UI)

Completed changes are recorded per version in [CHANGELOG.md](CHANGELOG.md).
