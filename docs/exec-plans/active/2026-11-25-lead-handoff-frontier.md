# Current Frontier — Lead handoff (2026-11-25)

**SUPERSEDED by `2026-12-06-lead-handoff-frontier.md` (kept for history).**

## Project

Zcode2Api: Go HTTP gateway (`cmd/zcode2api`, Go 1.25) that farms a pool of
ZCode (`zcode.z.ai`) accounts — SQLite `data/accounts.db` — and proxies
OpenAI/Anthropic-shaped chat + billing calls per-account through a SOCKS5
proxy pool. Ships a dashboard (`/api/*` + webui on `:3101`) and an embedded
node captcha solver (`internal/captcha/captcha_node`, `//go:embed all:`).
Layers: `internal/gateway` (HTTP API, account pool, schedulers),
`internal/upstream` (Origin wire calls: chat, billing/balance, marketing,
warm/claim, captcha), `internal/store`, `internal/config`, `internal/captcha`,
`internal/proxy`, `internal/util`.

## Recent work (all on `main`, not pushed)

- `2fd8962` — SLOP init: `AGENTS.md` discipline block, `docs/FEATURE_INTAKE.md`,
  `docs/WORKSPACE_PROTOCOL.md`.
- `355a755` — claim: `BillingClientVersion` 4.0.0; `billing/preview` sends only
  `Authorization`+`X-Device-Mid` (full header bundle caused HTTP 429, measured);
  `[claim-tick] … no offer (preview: <state>, banner: <state>)` once/account/UTC-day.
  Peer-written, Lead-ACCEPT (`rul_a51ad446`).
- `76a2fe2` — claim tick + daily warm include `status="expired"` accounts
  (expired = lapsed plan = the accounts that need the gift). `revoked`/`disabled`
  still skipped; chat eligibility unchanged. Peer-written, ACCEPT (`rul_2674031f`).
- `99a5848` — `docs/WORKSPACE_PROTOCOL.md` placeholders filled (quizlens
  conventions: review bar, model routing, Human-decides incl. Pi deploy rules).

Peers used: `slop-devin-peer/swe-2-high`, `modeId: bypass`, notifyOnFinish.
Verification norm: `go vet ./... && go test -count=1 ./... && go build
./cmd/zcode2api` + deletion-sensitivity probe (revert fix → named test fails).

## Deployments

- **Production = `root@192.168.2.51`** (RPi4, aarch64, ssh works passwordless).
  Compose dir `/root/home-lab-pi/zcode2api`, `./data`→`/app/data`, `.env`.
  Running `zcode2api:76a2fe2-arm64` (sha256:ca6d730d…) since 11-23 ~04:37 UTC,
  23 accounts, 30 SOCKS5 lines `192.168.2.10:1081–1110` (1081/1082 paused).
  `auto_claim='1'` (set 11-23 via `POST /api/settings` with `quota_refresh_min:0`
  — that POST writes every numeric field, send current values back).
  Images on Pi: `zcode2api:prev-355a755-arm64`, `zcode2api:prev-deploy-v4`,
  `zcode2api:deploy-v4`. Backups: `data/accounts.db.bak-20261123-*-pre-*`,
  `/root/backups-zcode2api/data-*`, `docker-compose.yml.pre-*`.
- **Local box** (`/home/longphamdev/codespaces/Zcode2Api`, container `zcode2api`,
  compose project `zcode2api`) — dev/dev-fleet, 3 accounts, direct egress, still
  on `355a755` (no 76a2fe2; its accounts aren't expired so unaffected).
  NOT production.

## Claim status / open questions

- Auto-claim ticks every 5 min on prod for all 23 accounts; faces healthy
  (`preview: ok-empty, banner: ok-empty`, no 429s in tick). **No gift offered
  since 11-17.** Offers appear in a daily window ~11:00 UTC (19:00 ICT):
  successful "ZCODE GLOBAL BUILD" claims happened 11-16/11-17 ~11:02 UTC,
  plan ends_at ~next-day 01:00 UTC. Root cause (version vs. campaign ended)
  unproven — 4.0.0 outside the window returns empty identically.
- Preview still 429's occasionally with minimal headers (prod manual claim-all
  11-24, local tick 11-23/11-24 one account) — intermittent, not fatal (banner
  face covers enumeration).
- `quota_refresh_min=0` stored (POSTing settings kept 0). Quota monitor loop
  off since 11-23 restart → `expired` marks won't update (accounts that re-gain
  a grant stay out of chat serving until status clears — `expired` is never
  un-set anywhere; flag for Human if it matters).
- Proxy lines 1105–1110 showed `failed after 3 lines` during a manual claim-all
  on 11-24 (flaky egress server side, same pattern as 11-22). Health probe
  11-23: all 30 lines alive, distinct exit IPs.
- Once/day no-offer dedup means a banner failure inside the window stays silent
  after the day's first line (state-change reset would fix; not done).

## How to build/deploy

- Build/test: `go vet ./... && go test ./... && go build ./cmd/zcode2api`.
  Tests: `internal/gateway`, `internal/upstream` httptest suites; deletion-sensitive.
- **arm64 Pi image (never build on the Pi):**
  `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o $B/zcode2api ./cmd/zcode2api`
  then a 3-line Dockerfile (`FROM node:22-alpine`, `COPY zcode2api .`) →
  `docker buildx build --platform linux/arm64 -t zcode2api:<sha>-arm64 --load $B`
  → `docker save | gzip -1 | ssh root@192.168.2.51 'gunzip | docker load'`.
  Verify binary embeds solver: `grep -a -c captcha_node/node_modules/happy-dom <bin>`.
- Swap on Pi: backup DB via sqlite `backup()` (integrity-check it), `cp -a data .env`
  to `/root/backups-zcode2api/`, tag current image `prev-*`, edit compose `image:`,
  `docker compose up -d`. No `down`, no deletes. Local deploy: `docker compose
  build && up -d` (node_modules must exist in `internal/captcha/captcha_node` —
  git-ignored but embedded; Dockerfile never `npm ci`s, a fresh-clone image ships
  without them — known bug).

## Conventions / warnings

- Repo `upstream` remote is `D3-vin/Zcode2Api`; reference client for claim-wire
  parity is TS `TriDefender/zcode-api` (clone at `/tmp/zcode-api-upstream`,
  `src/claim/*`); its `DEFAULT_APP_VERSION` moves fast — currently 4.0.0.
- Token hygiene: JWTs live in `accounts.db`; read via `mode=ro` URI; never echo
  into logs. `.env`, `tokens.txt`, `proxy.txt`, `data/` git-ignored.
- `POST /api/settings` writes every numeric field incl. `quota_refresh_min`
  (defaults 0) — echo current values to avoid clobbering.
- Claim offers: `billing/preview` (minimal headers!) + `marketing/touch`
  (zh-CN, seq=0) — a campaign may be banner-only. 1003 already-claimed = success.
- No heartbeats currently active (one-shot 11-23 window check ran and expired).
- No push, no `gh` ops without Human.

## Addendum 2026-11-28 — upstream divergence + handoff #2

**Upstream (`D3-vin/Zcode2Api`) fetched 11-28: 12 new commits since merge-base
`b2bbe39`.** Merge would conflict 5 files (`config.go`, `dashboard.go`,
`forward.go`, `scheduler.go`, `warm.go`).

- Fingerprint/models now ahead of ours: `ClientVersion`→4.0.0 chat fingerprint
  (`5b910d0`, incl. `mac_ping_system.json`), `AppVersion`→1.1.1, default model
  `GLM-5.3`→**GLM-5.4** + all aliases remapped (`1410002`).
- `88ed39b` rewrote `ClaimOfferedPlans`: merges `billing/preview` +
  `marketing/touch?seq=0` offers (`claimOffer{id,name,campaign}`),
  **`confirmTouch` per campaign_id after claim**, 3007 retry once w/ re-minted
  captcha, "already have" path.
- `edf55bc` (community): daily warm includes expired **+ revives `expired` when
  billing shows a real grant** — solves our flagged gap ("expired never
  un-set"). Non-stream empty-200 replies failover to next account. Claim-all
  capped 4 workers + per-account pause; webui hides stale quota of expired.
- `ce33c7c`: `CLAIM_WORKERS` / `CLAIM_PAUSE` env (default 400ms). `27a6f74`:
  bulk-add accounts API. `913b084`: GH Actions release workflow.
- **Upstream still sends the full billing header bundle on preview/touch/claim**
  (`getJSON`→`billingHeaders`) — our measured 429 fix (`355a755` minimal
  headers) is NOT upstreamed; they only throttle to compensate. Keep ours on
  any merge.
- **Upstream still has the direct-egress bug**: `dashboard.go` calls
  `unbindAccount` for "direct" (= random pool line); our `ac42285` fixed it.
- Human asked "upstream vs us who's better" 11-28 → answered: upstream leads on
  features, we hold the 2 measured fixes. Pending Human decision: integrate
  upstream (port their feature set, keep our minimal-headers + direct-egress)
  or track only. Neither side has proven whether the gift campaign ended.

**Tooling snag:** `gh` CLI broken in this seat — `~/.config/gh/hosts.yml` has
tokens but `gh auth status` reports no login (likely malformed YAML under
`users:`). Public API works for reads; gh writes need Human anyway.

**Handoff:** Lead seat handed to `4da7da97-a2cb-4d39-8ec7-decac65fb8c8`
(claude-sonnet-5-5-medium) per Human verbatim 11-28 via Supervisor III.
