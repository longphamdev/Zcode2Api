# Workspace Protocol

> Optional per-repo dispatch, review, and validation policy (Lead-facing; Lead passes only applicable technical constraints to writers). Do **not** restate global operating rules; delete any unused section.

## Strictness, Decision Boundary & Review Routing
- **Default review bar:** `<no separate review | single fresh review | heterogeneous different-model-family review>`
- **Task classes deviating from default:** `<e.g., schema/auth/migration -> fresh read-only consult before implementation; unresolved disagreement -> see reference/adjudication.md>`
- **Human must decide here (beyond global boundary):** `<e.g., public API breaks, pricing/billing changes, production data retention>`

## Model Routing & Dispatch Defaults
- **Supervisor:** `<mid-tier provider/model, e.g. claude-sonnet-5-5-medium / gpt-6-2-sol-medium / pi — avoid flagship models>`
- **Lead (standard / complex):** `<standard provider/model, e.g. claude-sonnet-5-5-medium or gpt-6-2-sol-medium>` / `<stronger provider/model, e.g. claude-opus-5-5-medium>` (`modeId`: `<bypass for devin | omit for pi>`)
- **Writer (standard / complex):** `<fast provider/model, e.g. swe-2-flash-medium>` / `<stronger provider/model>` (1 fresh Writer per slice; delegate heavy `exec` prototypes to a short-lived Peer)
- **Fresh Read-Only Review:** `<different-model-family provider/model, e.g. gpt-6-2-sol-medium>`
- **Process Watch (optional, off by default):** `<lightweight provider/model, e.g. slop-pi-observer/...>`
- **Context Handoff Target:** hand off Lead/Supervisor near `~200k` tokens (or every 2–3 slices) to prevent expensive cold-cache rebuilds after idle gaps.

## Validation & Environment Exclusivity
- **Official acceptance command(s):** `go vet ./... && go test ./...` (Go toolchain per `go.mod`, `go 1.25.0`); add `go build ./cmd/zcode2api` when a slice touches build/embed paths. Cross-platform release build is `./build.sh` (Human-run; outputs to ignored `build/`).
- **Package-manager boundary:** Go modules (`go.mod`/`go.sum`) for the whole repo. The only npm project is `internal/captcha/captcha_node/` (`package.json` + `package-lock.json`, deps `happy-dom`, `undici`); use `npm ci` inside that directory only. Its `node_modules/` is git-ignored but embedded into the binary via `//go:embed all:captcha_node` (`internal/captcha/embed.go`), so it must be installed before any release build.
- **Shared resources / exclusive locks:** HTTP port `3101` (default `PORT`, also `docker-compose.yml`); runtime state in git-ignored `data/` (`data/accounts.db`, extracted `data/captcha_node`) and local seed files `.env`, `tokens.txt`, `proxy.txt` — never run two live gateway instances against the same checkout's `data/`, and never commit these files.

## Publication & External Effects Policy
- `git push` is **Human-executed only** (mechanically denied on Devin/Claude/Codex; enforced behaviorally on Pi).
- `gh` forge operations (creating/commenting issues or PRs) are denied on writers/reviewers and require **explicit Human authorization** before Lead executes them.
- Other external side effects (deploys, external API writes) are denied by default unless explicitly authorized by Human.

## GitHub Issues Hygiene
- Create issues only in Human-approved batches (keep active open issues small, e.g. 3–5 max; rolling wave per Milestone/Epic).
- Skip issues for Tiny fixes; every issue must be a verifiable vertical slice (<= 15 lines: Outcome, Scope/Exclusions, Dependencies, Acceptance).
- Never paste raw test logs or review transcripts into issues; closeout comment is 3–4 lines (commit/PR SHA, disposition, verification summary, residual risk).
- Only Human closes issues/Epics after final review.

## Repo-Specific Anti-Patterns To Watch
- Changing `internal/captcha/captcha_node/` without `npm ci` there first: the embedded solver tree silently ships without `node_modules`.
- `<add 1 line per further concrete recurring pitfall observed in this repo>`
