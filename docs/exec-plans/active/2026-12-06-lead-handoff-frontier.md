# Current Frontier — Lead handoff (2026-12-06)

Supersedes `2026-11-25-lead-handoff-frontier.md`. Written by Lead
`4da7da97-a2cb-4d39-8ec7-decac65fb8c8` as the final assignment before seat
handoff; everything below is verified against live prod or git as of 12-06.

## Project

Zcode2Api: Go HTTP gateway (`cmd/zcode2api`, Go 1.25) farming a pool of ZCode
(`zcode.z.ai`) accounts — SQLite `data/accounts.db` — proxying
OpenAI/Anthropic-shaped chat + billing calls per-account through a SOCKS5
proxy pool. Dashboard + `/api/*` on `:3101`, embedded node captcha solver
(`internal/captcha/captcha_node`, `//go:embed all:`). In Human's fleet it runs
as a **CPA provider** (OpenAI-compat upstream behind CPA on the Pi).
Layers: `internal/gateway` (HTTP API, pool, schedulers), `internal/upstream`
(Origin wire calls), `internal/store`, `internal/config`, `internal/captcha`,
`internal/proxy`, `internal/util`.

## Repo / upstream state (checked 12-06)

- Remotes: `origin` = `longphamdev/Zcode2Api` (our fork), `upstream` =
  `D3-vin/Zcode2Api` (source of truth we track). Merge-base `b2bbe39`.
- Upstream at `832064a`, tagged through **v1.1.2**; **+16 commits** vs
  merge-base (+4 since the 11-28 fetch). Our `main` has ~60 commits they
  don't, including 2 measured fixes they lack:
  - `355a755` minimal billing headers (kills the 429 upstream still eats on
    preview/touch/claim — they only throttle to compensate).
  - `ac42285` direct-egress fix (their `dashboard.go` still calls
    `unbindAccount` for "direct").
- Meaningful upstream changes: `5b910d0` chat fingerprint → ZCode 4.0.0
  (CRITICAL, see below); `1410002` default model → GLM-5.4 + alias remap;
  `88ed39b` claim rewrite (merged preview+banner offers, `confirmTouch` per
  campaign_id, 3007 retry with re-minted captcha); `edf55bc` warm expired +
  revive `expired` on real grant + failover to next account on empty-200 +
  claim-all throttle; `f699d54` 1005 quota handling via fresh billing checks
  (conflicts with our reworked pool); `ce33c7c` `CLAIM_WORKERS/PAUSE` env;
  `27a6f74` bulk-add API; rest = CI/release plumbing (irrelevant to deploy).
- Merge would conflict ~5 files (`config.go`, `dashboard.go`, `forward.go`,
  `scheduler.go`, `warm.go`) + `pool.go` vs their `f699d54`. Surgical
  cherry-pick beats merge — see Next actions.

## KNOWN-BROKEN: chat is dead (fingerprint gate, proven 12-05/06)

- `POST /v1/chat/completions` → `origin returned a malformed response`;
  origin returns HTTP 200 with a 64-byte `{"code":0,"msg":"","logid":…}`
  envelope — **even with an ACTIVE plan** (verified on GLM-5.4 after the
  12-04 re-claim). This falsified the earlier plan-expiry theory.
- Cause: our chat fingerprint sends `ClientVersion 3.16.3` + old
  `mac_ping_system.json` + `Connection: close` + `DisableCompression`;
  upstream `5b910d0` aligns all four to the 4.0.0 client. Origin silently
  gates on it — same pattern as the billing app_version gate we proved and
  fixed at `355a755`.
- Secondary: `GLM-5.3-Flash` now 404s `model_not_found` — WEEKEND BUILD
  entitlements no longer include Flash; GLM-5.4 is the live model. Our
  `default_model` still says GLM-5.3.

## Deployments

- **Production = `root@192.168.2.51`** (RPi4 aarch64, passwordless ssh).
  Compose `/root/home-lab-pi/zcode2api`, `./data`→`/app/data`, `.env`.
  Container `zcode2api` on `zcode2api:76a2fe2-arm64` (restarted ~11-26).
  23 accounts, `auto_claim='1'`. Egress now also via `103.20.102.6:1089`
  (new line, not the 192.168.2.10 pool — bound after pool line deaths).
- **Plans:** all 23 on `ZCODE WEEKEND BUILD`, claimed by the auto-claim
  tick on **12-04 ~11:12 UTC** (`claimed=` log lines, hold=1796605200 →
  **period_end 2026-12-07 01:00 UTC**). Entitlement: GLM-5.4 300M.
- **Local box** — dev-fleet container, 3 accounts, still on `355a755`.
  NOT production.
- Claim cadence: tick every 5 min; gift windows observed ~11:00 UTC.
  WEEKEND BUILD appears to be a recurring Fri–Mon 01:00 UTC promo: first
  round was server-granted with no logged offer (weekend 11-28/29), second
  round claimed normally via tick 12-04. Plans lapse → upstream billing
  reports `empty grant` → accounts marked `expired` (hidden, kept in db).
- `quota_refresh_min=0` — quota monitor loop OFF: `expired` marks and plan
  staleness only update on manual `POST /api/quota/refresh` or
  `/api/accounts/refresh`; webui shows stale plan/quota otherwise.

## Seat / process state

- Lead seat: `4da7da97-a2cb-4d39-8ec7-decac65fb8c8` on **swe-2-high**
  (fallback: claude-sonnet + gpt-6-2-sol seats quota-blocked -32011 on
  11-28; swe-2-high ran fine all week). Handoff `74dff335` → `HANDED`.
  Supervisor III = `3c304bf1-cf12-40be-8e53-3558fc5c20fb`.
- Peers used historically: `slop-devin-peer/swe-2-high`, `modeId: bypass`,
  `notifyOnFinish`. Review bar (WORKSPACE_PROTOCOL): single fresh read-only
  review, different model family for credential/claim/captcha/deploy paths.
- No heartbeats/schedules active (the 11-30 claim-window probe ran 2× and
  expired). `gh` CLI write-auth broken in this seat (malformed
  `~/.config/gh/hosts.yml` under `users:`) — Human fixes.
- No push, no `gh` ops, no prod deploy without Human (per protocol).

## How to build/deploy

- Verify: `go vet ./... && go test -count=1 ./... && go build ./cmd/zcode2api`
  + deletion-sensitivity probe (revert fix → named test fails).
- arm64 image (never build on the Pi): `CGO_ENABLED=0 GOOS=linux GOARCH=arm64
  go build -trimpath -ldflags="-s -w" -o $B/zcode2api ./cmd/zcode2api` →
  3-line Dockerfile (`FROM node:22-alpine`, `COPY zcode2api .`) →
  `docker buildx build --platform linux/arm64 -t zcode2api:<sha>-arm64
  --load $B` → `docker save | gzip -1 | ssh root@192.168.2.51 'gunzip |
  docker load'`. Confirm solver embedded: `grep -a -c
  captcha_node/node_modules/happy-dom <bin>`.
- Swap on Pi: sqlite `backup()` the DB (integrity-check), `cp -a data .env`
  to `/root/backups-zcode2api/`, tag current image `prev-*`, edit compose
  `image:`, `docker compose up -d`. No `down`, no deletes.
- `POST /api/settings` rewrites every numeric field (incl.
  `quota_refresh_min`, default 0) — echo current values back.

## Next actions (ordered)

1. **Fix chat (the only blocker):** writer-Peer ports upstream `5b910d0`
   (ClientVersion 4.0.0 + new `mac_ping_system.json` + drop
   `Connection: close`/`DisableCompression`/manual-gzip) and the GLM-5.4
   model map/default from `1410002`. Cherry-pick applies near-clean — we
   never touched `chathttp.go`/`chatheaders.go`/`mac_ping_system.json`;
   `config.go` is a 1-line bump. Keep our `355a755`/`ac42285`.
2. **Deploy** — Human decision per protocol; arm64 build off-Pi then swap.
   Post-deploy acceptance = real `POST /v1/chat/completions` returns a
   message document on GLM-5.4.
3. **12-07 01:00 UTC:** WEEKEND BUILD lapses; confirm the tick catches the
   next campaign window (~11:00 UTC) and that `expired` accounts re-enter
   chat after a fresh grant (upstream `edf55bc` revive path would automate
   this — consider porting as follow-on with `88ed39b`).
4. `gh` auth repair — Human-side (`hosts.yml` malformed).

## Warnings / hygiene

- JWTs live in `accounts.db`; read via `mode=ro` URI, never echo to logs.
  `.env`, `tokens.txt`, `proxy.txt`, `data/` git-ignored.
- `main` is ahead of `origin/main` by several commits, unpushed (push =
  Human only).
- Claim wire parity reference: TS `TriDefender/zcode-api`; its
  `DEFAULT_APP_VERSION` moves fast — check it before bumping versions.
