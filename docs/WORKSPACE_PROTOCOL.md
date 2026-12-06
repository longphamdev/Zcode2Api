# Workspace Protocol

> Optional per-repo dispatch, review, and validation policy (Lead-facing; Lead passes only applicable technical constraints to writers). Do **not** restate global operating rules; delete any unused section.

## Strictness, Decision Boundary & Review Routing
- **Default review bar:** single fresh read-only review.
- **Task classes deviating from default:** fresh read-only review on the routed reviewer seat (a different model family than the writer whenever routing permits it) for: account credential handling (`data/accounts.db`, `.env`, `tokens.txt`, JWT/device-mid plumbing); the upstream claim flow and its wire identity (`internal/upstream` preview/marketing/claim, version and header sets); the captcha solver path (`internal/captcha`, embedded `captcha_node`); deployment/packaging (`Dockerfile`, `docker-compose.yml`, `build.sh`, the arm64 cross-build). Tiny fixes -> no separate review.
- **Human must decide here (beyond global boundary):** any production deploy to `root@192.168.2.51` (Raspberry Pi 4, arm64: cross-build the image off-Pi, never build on the Pi, back up `data/` and tag the previous image before swapping); changing claim/warm polling cadence, egress or proxy behaviour, or the `auto_claim` setting on production; using real account tokens against the Origin outside the running app; release builds via `./build.sh`.

## Model Routing & Dispatch Defaults
- **Human routing of 2026-12-06:** all seats run on the Pi harness. Lead uses `cliproxy/devin/gpt-6-2-sol`; all other seats use `cliproxy/qoder/Fast`. This supersedes earlier model-routing directives for this repo.
- **Supervisor:** `slop-pi-supervisor/cliproxy/qoder/Fast`
- **Lead (standard / complex):** `slop-pi-lead/cliproxy/devin/gpt-6-2-sol`
- **Writer:** `slop-pi-peer/cliproxy/qoder/Fast` (1 fresh Writer per slice; delegate heavy `exec` prototypes to a short-lived Peer)
- **Fresh Read-Only Review:** `slop-pi-peer-ro/cliproxy/qoder/Fast` — reviewer shares the writer's model per the Human mapping (peer-ro seats have no `exec`: mutation-probe style review tasks run on the Lead or a writer peer; peer-ro validates statically).
- **Process Watch (optional, off by default):** `slop-pi-observer/cliproxy/qoder/Fast`
- **Context Handoff Target:** hand off Lead/Supervisor near `~200k` tokens (or every 2–3 slices) to prevent expensive cold-cache rebuilds after idle gaps.

## Validation & Environment Exclusivity
- **Official acceptance command(s):** `go vet ./... && go test ./...` (Go toolchain per `go.mod`, `go 1.25.0`); add `go build ./cmd/zcode2api` when a slice touches build/embed paths. Cross-platform release build is `./build.sh` (Human-run; outputs to ignored `build/`).
- **Package-manager boundary:** Go modules (`go.mod`/`go.sum`) for the whole repo. The only npm project is `internal/captcha/captcha_node/` (`package.json` + `package-lock.json`, deps `happy-dom`, `undici`); use `npm ci` inside that directory only. Its `node_modules/` is git-ignored but embedded into the binary via `//go:embed all:captcha_node` (`internal/captcha/embed.go`), so it must be installed before any release build.
- **Shared resources / exclusive locks:** HTTP port `3101` (default `PORT`, also `docker-compose.yml`); runtime state in git-ignored `data/` (`data/accounts.db`, extracted `data/captcha_node`) and local seed files `.env`, `tokens.txt`, `proxy.txt` — never run two live gateway instances against the same checkout's `data/`, and never commit these files.

## Seat Handoff Ordering (mechanical, P1-C)
- A seat entering handoff runs `slop_handoff begin` with the named successor agent id: the record flips to `HANDING_OFF` (forward-only; per-agent seat, not per workspace). The predecessor must stop dispatch before `begin`.
- The named successor is REFUSED dispatch-flavored SLOP tools (`slop_record_ruling`, `slop_observe` create path, `slop_handoff begin`) until it acknowledges; the refusal names the ack path. `slop_handoff ack/list` and the status surfaces stay OPEN — the successor must be able to ack. Identity is the tool-context agent id, never env.
- Nothing on the daemon create/archive path BLOCKS on handoff state (Human-directive supremacy): `agent.create.after` records a warn-only FAULT if the registered spawn's parent is the named successor of an open same-role `HANDING_OFF` record; the spawn is NOT refused.
- ONLY the named successor may `slop_handoff ack` (flips to `HANDED`, stamps ackBy/ackAt). Archive the predecessor only after `HANDED`; archiving with an open `HANDING_OFF` records an archive-before-ack FAULT in every shape, childless archives included (no blocking archive hook exists — detection is the honest boundary).

## Resume After An Interruption (no ledger file)
On waking after a crash, restart, or lost context, resume from persisted surfaces — never restart from zero and never keep a parallel recovery log:
1. **Read persisted state:** `slop_workspace_status` (verdicts, signals, rulings) + the spawn registry + the active ExecPlan's Current Frontier section.
2. **Reconcile registry vs live seats:** `list_agents`/`get_agent_status` for every registry child; a dead or wedged child keeps its dirty work in place (never `reset`/`clean`) and is re-dispatched from the last known frontier with the original brief.
3. **Resume or re-dispatch:** an alive child continues its brief; a lost one gets a replacement spawn plus the last known frontier; record what was resumed/replaced and from which frontier in the plan's Current Frontier.

## Publication & External Effects Policy
- **Effect ordering:** external effects and pushes/merges to shared refs (merge-wave units included) run only in a turn AFTER a tool-persisted ACCEPT from `slop_record_ruling`; a failed ruling call aborts the effect.
- `git push` is **Human-executed only** (mechanically denied on Devin/Claude/Codex; mechanically denied on Pi at the direct-argv level via the versioned `harness/pi/slop-guard.ts` extension, materialized into every Pi seat and registered in its `settings.json` `extensions`).
- `gh` forge operations (creating/commenting issues or PRs) are mechanically blocked on ALL SLOP **Pi** seats including Lead (same Pi guard extension; Human-authorized gh runs happen on the Human's own terminal).
- **Pi guard residuals (honest boundary):** the guard extension runs inside the seat's Pi process only; it cannot block OS effects from processes spawned outside Pi's tool surface (the Human's own terminal, the daemon, or any process outside the seat). MCP-server tools are covered only insofar as they route through Pi's bash tool; a server that spawns shells itself is outside this ring. `!`/`!!` user_bash commands are covered. Within a bash call the matcher is argv-position honest at the direct-command level (plus runner prefixes `sudo`/`env`/`xargs`/`timeout`/`eval`/`command`/`nohup`/`find -exec`, shell `-c` wrapping incl. `pwsh -c`, and a fail-closed substitution gate on backtick/`$(...)` co-occurring with `git push`/`gh`) — indirect execution (write-script-then-run, aliases/functions, shell variables, general interpreters like `node -e`/`python3 -c`, `git send-pack` plumbing, `ssh remote 'git push'`) is NOT caught and remains prompt-level + P0-2 territory. The daemon-level spawn guard (P0-2) remains the outer ring.
- Other external side effects (deploys, external API writes) are denied by default unless explicitly authorized by Human.

## GitHub Issues Hygiene
- Create issues only in Human-approved batches (keep active open issues small, e.g. 3–5 max; rolling wave per Milestone/Epic).
- Skip issues for Tiny fixes; every issue must be a verifiable vertical slice (<= 15 lines: Outcome, Scope/Exclusions, Dependencies, Acceptance).
- Never paste raw test logs or review transcripts into issues; closeout comment is 3–4 lines (commit/PR SHA, disposition, verification summary, residual risk).
- Only Human closes issues/Epics after final review.

## Repo-Specific Anti-Patterns To Watch
- Changing `internal/captcha/captcha_node/` without `npm ci` there first: the embedded solver tree silently ships without `node_modules`.
- `<add 1 line per further concrete recurring pitfall observed in this repo>`
