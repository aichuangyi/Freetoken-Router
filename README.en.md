# FreeToken Router - Free LLM Aggregation Gateway

[中文](README.md) | English · Full version history in [CHANGELOG.md](CHANGELOG.md)

Portable single-file exe, unzip and run. Double-click `FreeTokenRouter.exe` to open a **standalone desktop window** (WebView2 engine, no browser address bar). It runs a local OpenAI-compatible service (default `127.0.0.1:34567`) that aggregates the keys of several free channels and routes requests across them.

## Directory layout

| Path | Purpose |
|---|---|
| `dist/` | **Your working directory**: contains real keys, stats and logs — do not hand it out |
| Release package | `FreeTokenRouter-v1.1.1.zip`: exe + README + README.en + CHANGELOG + LICENSE + empty config template, unzip and run |
| `*.go` / `go.mod` | Source (Go 1.23; the desktop window uses a pure-Go WebView2 binding, no CGO) |
| `config.json` | Config template (placeholder keys), copied into `dist/` when building |
| `build.bat` | Build script, writes `dist/FreeTokenRouter.exe` |
| `pack.bat` | Clean packaging script, writes `FreeTokenRouter-v1.1.1.zip` |
| `*_test.go` | Unit and integration tests |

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
| Models | Provider list on the left, that provider's model list on the right with measured TTFT / TPS and failure counts. **No quota display**: every vendor's reset window and every model's consumption multiplier differ, so no accurate number exists (see "Why quota is not shown"). On narrow windows the list collapses to a rail and tables wrap; the config pane always stays beside the list (never drops below it), and at very narrow widths (≤520px) the list becomes a row of pills on top. No horizontal scrollbar at any width |
| Chat | Pick the gateway model `freetoken-auto` (chosen by provider order) or a concrete model and send a message; shows the channel actually used, the latency and the response; supports streaming |
| Logs | Tail of `freetoken-router.log` (last 300 lines), with optional 2-second auto refresh |
| Settings | Add, remove and edit providers, API Keys and model lists; choose the interface language (Chinese / English) and theme (dark / light); enter the admin password when accessing remotely (stored in this browser only); saving hot-reloads immediately (port changes need a restart). Quota limits (`rpm/rpd/tpm/tpd`) are not in the UI — edit `config.json` when you need them |

The window needs the system WebView2 runtime (Windows 10/11 normally ships it with Edge). When it is missing, the app falls back to the system browser and everything still works. Closing the window exits the program. Set `"open_browser": false` in `config.json` to run without a window.

The program icon is a deep-blue gradient tile with a teal ring and three spokes (the hub that aggregates several channels). It is embedded in the exe, so the title bar, taskbar and Explorer all show it. The source is `assets/icon.ico` (drawn by `assets/gen_icon.ps1`); embedding is provided by `app.manifest` + `rsrc_windows_amd64.syso`. After changing the icon, regenerate and rebuild: `rsrc -arch amd64 -manifest app.manifest -ico assets/icon.ico -o rsrc_windows_amd64.syso`, then `go build`.

The exe is built for the Windows GUI subsystem, so double-clicking never opens a console; the runtime log goes to `freetoken-router.log` next to the exe.

## Routing: provider order

Set the client's `model` to **`freetoken-auto`** (the only model listed by `/v1/models`). The gateway walks the `channels` array in `config.json` in order: **the topmost provider is tried first**, and it only falls back to the next one when quota runs out, when the provider has entered cooldown after repeated failures, or when the request does not fit. `model` set to `auto` (or left empty) behaves the same. You can also name a concrete model (e.g. `deepseek-ai/DeepSeek-V3`); the gateway then looks for a channel that serves it.

Reordering happens on the **Models** page with the ▲▼ buttons on each row, and takes effect as soon as you save.

Within a single provider, models are still picked by load spreading, measured latency and error rate — all measured, nothing to fill in.

## Context window and max output

The two fields in your client (context window / max output) are only **safe floors**, they do not have to track upstream:

- "Context 64000" and "Max output 8192" are enough — they only decide when the client itself starts truncating the conversation;
- Whether a request actually fits is decided by the gateway from **the real size of this request** and **the actual window of each candidate**.

The real window is a moving target: a free tier gives 128k until it runs out, and the next provider may only offer 64k. So the gateway does four things:

1. **Remembers windows per model** (`channel.model_limits`, e.g. `{"m": {"context": 128000, "max_out": 8192}}`). Clicking "Fetch models" on the Models page fills in the `context_length` and `top_provider.max_completion_tokens` that upstream `/v1/models` reports; when it reports nothing, fill them in by hand — empty means unknown, and nothing is blocked.
2. **Skips candidates that cannot fit**: it estimates the size from `messages` (roughly 1 token per Chinese character, 4 characters per token in English) and does not even try a candidate whose `context` is exceeded, saving a request that is bound to fail with 400.
3. **Clamps the output length**: if the client asks for `max_tokens: 64000` and this candidate only allows 4096, 4096 is sent. Clamping only happens when `max_out` is known — otherwise the request passes through unchanged, so normal answers are never cut short.
4. **Learns from errors**: when upstream still answers "context length / too long", the size of that request is recorded as that model's limit (memory only, nothing written back to `config.json`, forgotten on restart). These errors **do not count as model failures** and never push a model into cooldown.

When no candidate can fit, the answer is a plain **400** stating how much was roughly needed and how much the largest candidate allows, instead of a vague 503. `GET /v1/models` reports the **smallest** `context_length` among all candidates, so a client that truncates to it will not blow up when the next request lands on a small-window candidate.

## Failures and retries

A single request tries at most 3 candidates, and it only switches while nothing has been written back to the client yet:

| Upstream status | What happens |
|---|---|
| Connection error / 408 / 425 / 429 / 5xx / 522 / 524 / 529 | Counted as a channel failure, move to the next candidate |
| 401 / 403 | That key is disabled (marked `disabled` in `stats.json`), move to the next candidate |
| 429 | That key cools down for 20 seconds, move to the next candidate |
| 400 / 404 / 422 and similar | The request itself is wrong, **passed back unchanged**, the channel is not penalised |
| 200 but the body is `{"error":...}` | Switch to the next candidate before committing headers |

Streaming requests validate the first frame before committing headers, so "upstream returns 200 but the first frame is an error" can still fail over. Once streaming has started, a mid-stream break cannot switch providers — it can only end.

## Configuration

```json
{
  "listen": "127.0.0.1",
  "port": 34567,
  "auth_token": "",
  "channels": [
    {
      "name": "openrouter",
      "base_url": "https://openrouter.ai/api/v1",
      "api_key": "${OPENROUTER_KEY}",
      "models": ["model-a", "model-b"],
      "enabled": true,
      "rpm": 15,
      "rpd": 1500,
      "tpm": 0,
      "tpd": 0,
      "model_quotas": {
        "model-b": { "rpd": 50, "tpd": 100000 }
      }
    }
  ]
}
```

- **`listen` / `port`**: listen address and port. The default is loopback only. Changing it to `0.0.0.0` exposes the service on the LAN and **requires `auth_token`** — without one the program refuses to start and says why. `admin_token` only covers `/api/*` and cannot stand in for `auth_token`, otherwise anyone on the same subnet could silently burn your quota
- **`auth_token`**: the client token, given to Cherry Studio and friends as the API Key; when empty, `/v1/*` is not authenticated. Do **not** use it as the admin password
- **`admin_token`**: the admin password protecting `/api/config`, `/api/status`, `/api/logs` and the other UI endpoints; when empty it falls back to `auth_token`
- **`api_key`**: the API Key of this provider. **One key per provider is all you need** — several keys on the same account share one quota, so adding more does not add quota, it only complicates the config, the scheduling and the UI. Old configs that use an `api_keys` array keep only the first key on load (the rest are dropped and not written back). `${ENV_VAR}` placeholders are supported (e.g. `"${OPENROUTER_KEY}"`): the literal placeholder stays in the file and is expanded only when a request is sent, so pressing Save in the UI never freezes it into plaintext. Values that look like a template (`你的_`, `your_`, `xxx`, …) are ignored and disable that channel
- **`rpm` / `rpd` / `tpm` / `tpd`**: per-minute requests, per-day requests, per-minute tokens and per-day tokens for that provider's key; `0` means unlimited. **Quotas are filtered before routing**, so an exhausted channel is skipped in favour of the next candidate (another model, or another provider). The daily window rolls over at **UTC midnight** (the free tiers of OpenRouter, OpenAI and others reset at 00:00 UTC)
- **`model_quotas`**: per-model quota overrides — the key is the model name, the value uses the same `rpm/rpd/tpm/tpd` fields, and **fields you leave out add no model-level limit**. Both layers apply at once: the key-level number is the budget shared by every model on that channel, while a model-level number is counted for that model alone — so `{ "rpd": 50 }` means "at most 50 a day for this model on this channel, and it does not eat into the other models' budget". Model-level counters live **in memory only**, so the day's progress resets when the program restarts (better to retry a few times and hit a real 429 than to under-report what is available)

> **Why quota is not shown in the UI** (since v0.5.8): the free tiers of these vendors have **different reset windows** (some roll over every 5 hours, some at UTC midnight, some monthly), and **different models consume a key's budget at different rates** — and upstream offers no common "remaining quota" endpoint. Any "remaining quota" figure could only be a guess, so the UI says nothing rather than showing a table that is wrong. The quota block is gone from the interface; `rpm/rpd/tpm/tpd/model_quotas` still apply exactly as before (they limit "how much *we* may use", not "how much upstream has left"). For the real remaining amount, look at each vendor's own console.

### Built-in providers (in the template, cannot be deleted in the UI)

| Name | Base URL | Notes |
|---|---|---|
| `openrouter` | `https://openrouter.ai/api/v1` | Fill in the model names yourself |
| `sensenova` (SenseTime) | `https://token.sensenova.cn/v1` | Fill in the model names yourself |
| `agnes` | `https://api.agnes-ai.cn/v1` | Fill in the model names yourself |
| `tokenrouter` | `https://api.tokenrouter.com/v1` | Fill in the model names yourself |
| `qiniu` (Qiniu Cloud) | `https://api.qnaigc.com/v1` | Fill in the model names yourself |

The `api_key` and `models` of all five built-in providers are deliberately empty in the template (a provider with no key or no models is disabled automatically, so you never get a channel that "looks online but fails on the first request"). To fill them in: open the **Models** page → select the provider on the left → enter `API Keys` on the right (one key per provider) → click "Fetch models" to pull the upstream model list automatically (or use "+ Add model" to type them in) → "Save". To add a provider that is not in the list, click "+ Add custom provider" at the bottom of the left-hand list.

## Statistics

`stats.json` is written once the program runs (atomically: write `.tmp`, then rename):

- Per model: streaming TTFT, non-streaming TTFB, TPS, request count, error count, consecutive failures, cooldown deadline, cumulative tokens
- Per key: requests and tokens today, cooldown, disabled flag (only a hash of the key is stored, never the key itself)
- Latency uses a sliding average (α=0.2), so it gets more accurate the more you use it
- Two consecutive failures start a cooldown (30s, exponential backoff, capped at 5 minutes); a success clears it, and the first request after a cooldown expires acts as a probe
- Token counts prefer upstream `usage.completion_tokens`, and fall back to a character estimate (about 3 characters per token for streaming)
- **Two different things are counted, and the UI says which is which**:
  - `totals` / `daily` (the "Total requests" and "Requests today" cards on the Console) count **client requests**: one request counts once, success or failure; being rejected by cooldown or quota, having every upstream fail, a 404 and so on all count as failures
  - `models` / `keys` (the channel cards and model rows) count **upstream attempts**: one client request may try several candidates, and every real attempt against an upstream counts once, so the attempt count can be higher than the client request count

## Hot reload

Changes to `config.json` take effect within about a second (providers, keys, quotas). Port and listen address changes need a restart.

## Auto-update

Five seconds after startup the gateway checks the latest release of [aichuangyi/Freetoken-Router](https://github.com/aichuangyi/Freetoken-Router) on GitHub (`FTR_UPDATE_API` can point the check elsewhere, for testing only). Before an automatic update a dialog announces the new version: OK updates and restarts now to run the new version; Cancel skips this run while the update package is downloaded in the background, and the next startup swaps it in before the window opens — you open straight onto the new version, with no "run the old one first, then restart later" (and no asking again); manual "Update now" does not ask. When a newer version is found it downloads the release package, takes `FreeTokenRouter.exe` out of it, replaces the running program and restarts: `config.json` and the statistics stay where they are, so an upgrade never needs reconfiguring. The Settings page has the current/latest versions, manual "Check / Update now", and the "Update automatically on startup" switch.

- **Automatic check throttling**: `auto_update` defaults to on (can be turned off in the root object of `config.json`); each version is attempted automatically at most once per 24 hours, so a failure does not repeat on every startup
- **Pre-download on cancel**: choosing Cancel silently downloads the update package to `FreeTokenRouter.exe.pending` next to the exe (a failure is silent and retried on next startup); the next startup validates it and swaps it in before opening the window, so you open straight onto the new version; a corrupt package or one without a pending-update marker is discarded and the normal flow takes over
- **Package checks**: the downloaded byte count must match what GitHub reports (blocks proxy error pages); GitHub also reports a SHA256 digest, which is verified byte-for-byte when present (blocks same-length substitution); the zip must really contain `FreeTokenRouter.exe` as a PE image; the old file is kept as `.old` before replacement
- **Restart**: the new process writes a ready marker as soon as its config loads; the old process sees the marker and exits immediately, freeing the port; the new process cleans up `.old` after binding succeeds. If binding fails, the new process rolls back `.old` itself and exits quietly
- **Rollback**: if the new version misbehaves, rename `FreeTokenRouter.exe.old` back to `FreeTokenRouter.exe` (the old process has already exited; restart manually)
- **Antivirus false positives**: self-replacing the exe may trigger some antivirus products; add trust — the program contains no malicious code
- **API**: `GET /api/update` (no password on loopback, result reused within a minute), `POST /api/update` (admin password required)

## Health probes

On startup the gateway automatically sends one tiny real request (`max_tokens: 16`, prompt `ping`) to **every configured model of every enabled provider**, answering "are these channels usable today". The UI has not shown probe results since v0.5.1; to read them or to re-check now, call `POST /api/probe`.

- **When**: one automatic sweep at startup; nothing else. Call `POST /api/probe` to re-check (restarting also re-checks)
- **Categories**: usable / invalid key / rate limited / model not found / empty response / upstream failure / request rejected / timeout / network error / not probed
- "Model not found" is not decided by 404 alone: the `error.message` is also scanned for `invalid model`, `does not exist`, `model_not_found` and similar — aggregators often report a missing model as 400 or 403
- A `200` with an empty `choices` and no `usage.completion_tokens` counts as "empty response", not as usable (reasoning models do exactly this when `max_tokens` is too small)
- A `400` whose message mentions `max_tokens` / `max_completion_tokens` counts as **usable** (the gateway merely does not accept that parameter), so a good channel is never marked red for it
- **Isolation boundary**: a probe writes only the `probe` result and key-level quota (`quota.Reserve` / `CoolKey` / `DisableKey`); it **never touches** `ModelStats` (`req_total`, `consec_fails`, model cooldown). It therefore cannot change routing order, so there is no "a bad probe quietly starves a good channel", and conversely the quota a probe consumes is real and has to be accounted for
- Users who keep keys in `${ENV_VAR}` are not affected: the variable is expanded when the request is sent, and an empty expansion marks that key "not probed" and skips it
- Results are stored in the `probe` field of `stats.json` and only exposed through the API: `GET /api/probe` for the latest results, `POST /api/probe` (optionally with `?channel=name`) to re-check immediately. **The UI does not show probe results** (since v0.5.1, so ordinary users are not handed a "not probed" they cannot use)

Optional settings (the `probe` section of the `config.json` root object; every field may be omitted — this is a fragment, not a whole file):

```json
{
  "probe": {
    "enabled": true,
    "timeout_sec": 12,
    "max_tokens": 16
  }
}
```

Set `"enabled"` to `false` if you do not want the program sending probe requests.

## Build

Go 1.23+ is required. Double-click `build.bat`, or:

```bash
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
go mod download
go build -ldflags "-s -w -H windowsgui" -o dist/FreeTokenRouter.exe .
```

The result is a single exe (GUI subsystem, no console on double-click) in `dist/`, which together with `config.json` makes up the delivery folder. The window needs the system WebView2 runtime and falls back to the browser when it is missing.

## Tests

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...   # needs cgo, see "Race detection" below
```

Coverage: failover on 429, retry when the first streaming frame is an error, rejection of a null request body, pass-through of multimodal content, no retry on 4xx, `auth_token` validation, RPD quota exhaustion, cooldown skipping, ordering, and the two-level quota isolation (key level and key+model level) plus a concurrency stress test.

### End-to-end smoke test (no real keys needed)

```bash
go test -run TestSmoke -v
```

`smoke_test.go` starts an in-process mock OpenAI upstream (slow model 250ms, fast model 20ms, validates the Bearer key, supports streaming) and drives the gateway request by request, asserting which model actually served each one:

| Case | Expectation |
|---|---|
| `freetoken-auto` | the `dead` channel fails to connect, so it falls back to the first model of `up` |
| `model=auto` | the alias follows provider order the same way |
| Streaming request | 200 with a valid SSE body |
| Named model `fast-m` | goes straight to that model |
| Named model `strong-m` | `dead` has it but cannot connect, so it falls back to `up:strong-m` |

All the Go tests use `httptest`: they never write `stats.json` and never occupy a port. For black-box verification of a built exe, `python tools/smoke.py` still works (it copies the exe to a temporary directory and additionally checks that `stats.json` is created).

### Race detection (-race)

`-race` needs cgo, which on Windows means a gcc-compatible C compiler. Without gcc you can use llvm-mingw's `clang` (unpack it, no installation needed):

```powershell
$env:PATH = "<llvm-mingw>\bin;$env:PATH"
$env:CGO_ENABLED = "1"
$env:CC = "<llvm-mingw>\bin\clang.exe"
go test -race -count=1 ./...
```

`concurrency_test.go` starts 100 goroutines that all compete for the quota of one model, checking both for data races and that the counters come out exact (no lost and no double-counted requests or tokens).

## Status page

Open `http://127.0.0.1:34567/` in a browser to watch the service (double-clicking the exe opens the desktop window by default).

API authentication: `/api/status`, `/api/config` and `/api/logs` are unauthenticated when the request comes from the loopback address. Once `listen` is set to `0.0.0.0` and the service is reachable from the LAN, these management endpoints require `Authorization: Bearer <admin_token>` (falling back to `auth_token` when `admin_token` is unset; when both are empty the program refuses to start). `/v1/*` always validates `auth_token` only. When accessing remotely, enter the token once under "Settings → Admin password (optional)": it is kept in this browser and never written back to `config.json`.

## Known limitations

- Port and listen address changes need a restart (channel configuration hot-reloads)
- Streaming now waits for the first frame that actually contains content before writing response headers (a first frame carrying only the role, or an upstream that answers with a JSON error, still fails over), but once bytes are written the provider cannot be changed
- Probes only run once at startup and are not re-swept automatically; on a long-running instance the results go stale (the UI has not shown probe results since v0.5.1 — use `GET /api/probe`, or `POST /api/probe` to re-check)

## Not implemented yet

- [ ] Score channels automatically with test prompts at startup
- [ ] Support `/v1/embeddings` and similar endpoints
- [ ] Cross-compile for Linux and macOS
- [ ] Use a one-time login that exchanges for a session token on management endpoints reached from the LAN, instead of sending a plaintext token on every request
- [ ] On 401/403 punish only the affected key, not the whole model
- [ ] Implement `Channel.weight` (weighted distribution) or drop it from the template
- [ ] One-click config export/import (today you either edit `config.json` or save from the UI)
- [ ] Add an `admin_token` field to the Settings page (today it can only be edited in `config.json`)
- [ ] Default the probe switch to off (today it is on by default and the UI shows no result)

Completed changes are recorded per version in [CHANGELOG.md](CHANGELOG.md).
