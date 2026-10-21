# para — Parallel CLI (agent reference)

Agent-facing Parallel from Bash: web search, page extraction, grounded answers,
research tasks, FindAll entity lists and monitors. Markdown on stdout;
usage, warnings, progress and per-URL errors on stderr.

## Setup
Key from https://platform.parallel.ai. `para config init` (prompts or reads
stdin), or `para config init --api-key ...`, or export `PARALLEL_API_KEY`
(overrides the file). Profiles: `--config <name>` (env `PARALLEL_CONFIG`,
default `default`) → `~/.parallel-cli/<name>/config.yaml`. `para config show`
masks the key.

## Global
- `--json` (= `--format json`) raw API JSON; `--format md|table|csv|tsv`.
- `--fields url,title,publish_date` projects result rows (dotted paths OK);
  with `--json` it emits a lean array instead of the full response.
- `--timeout 5m` per request; `--verbose` dumps requests/responses to stderr.
- Billed usage prints to stderr as `(usage sku_search=1)` in non-JSON modes.

## Commands
- `para search [objective] [-q query]...` — ranked pages with LLM-ready
  excerpts. The objective says what you need in plain language; `-q` gives
  3-6-word keyword queries (2-3 work best; without `-q` the objective is the
  query). `--mode turbo|fast|basic|advanced` (default advanced ~3s; fast ~700ms;
  turbo ~200ms), `-n 10`, `--include-domain a.com,b.com/docs` XOR
  `--exclude-domain ...`, `--after 2026-01-01`, `--country PL`,
  `--excerpt-chars N` (per result), `--max-chars N` (all results),
  `--max-age 600` (seconds of cache before a live fetch; min 600),
  `--fetch-timeout 10`, `--no-cache-fallback`, `--session <id>` (reuse the id
  printed on stderr to tie calls of one task together), `--client-model <id>`.
- `para extract <url>...` — page content. No objective → full page markdown
  only. `--objective "..."` and/or `-q ...` → focused excerpts; add `--full`
  (or `--full-chars N`) to also get the page. `--no-excerpts`. Same cache,
  session and budget flags as search. Per-URL failures go to stderr as
  `! <url>: <error_type>`; exit 1 when no URL could be read.
- `para images [objective] [-q ...]` — image search (`--mode fast|advanced`,
  `-n` up to 20, `--country`). md lists image URL + source page + size.
- `para ask <question>` — Responses API: one cited answer from live research.
  `-e low|medium|high` (~5-10s / 15-20s / 30-60s), `--stream`,
  `--include-domain` / `--exclude-domain`, `--instructions`, `--schema json`,
  `--previous <response-id>` (follow-up). `Sources:` list after the answer;
  response id on stderr.
- `para task run [input|-]` — Task API run: deep research or enrichment with
  per-field citations. `-p lite|base|core|core2x|pro|ultra|ultra2x|ultra4x|ultra8x`
  (default base). Output: `--schema <json schema>` (bare schema is wrapped;
  every property is marked required unless you set `required`) or
  `--output "text description"`; neither → auto. `--input-json '{...}'`
  for structured input. `--include-domain/--exclude-domain/--after`,
  `--country`, `--mcp [name=]url` (repeat), `--webhook url`, `--metadata json`,
  `--previous <interaction-id>`, `--progress` (progress events on stderr),
  `--wait`. Without `--wait` prints the run id.
  `para task result <id>` waits and prints; `task get <id>` status only;
  `task events <id>` progress stream; `task input <id>`.
- `para task batch --inputs <array|jsonl|lines>` — one spec over many inputs
  (task group, ≤1000 per request, chunked). Same `-p/--schema/--output`.
  Waits by default and prints one row per input (JSON output keys become
  columns) — use `--format csv`. `--wait=false` prints the taskgroup id;
  `para task group <id> [--wait]` resumes.
- `para findall run [objective]` — FindAll (beta): a verified list of
  entities. Spec: drafted from the objective (shown on stderr), or
  `--entity companies --condition "name=description"` (repeat), or
  `--spec @spec.json` (from `para findall ingest "<objective>" --json`).
  `-g base|core|pro|preview` (default core), `-n 10` matches, `--exclude name[=url]`,
  `--wait`. `findall result <id> [--wait] [--all]` (matches; `--all` = every
  candidate), `findall get|cancel|schema <id>`, `findall extend <id> --more N`,
  `findall enrich <id> --schema json [-p core]` (adds researched columns).
- `para entities <objective>` — fast people/company search (`-t companies|people`,
  `-n` 5-1000), seconds, table of name/url/description.
- `para monitor create <query>` — re-run a query on a schedule and record new
  events. `--frequency 1d` (1h-30d; `<n>h|d|w`), `-p lite|base|core`,
  `--schema json` (structured events), `--backfill`, `--webhook url`;
  `--snapshot <task-run-id>` re-checks a task's output instead.
  `monitor list|get|events|update|cancel|trigger|stats`.
- `para api <METHOD> <path> [-d json|@file|-] [-q k=v]... [-H Name:value]...` —
  any endpoint (task groups, memory under `/v1beta/memory/...`, chat
  completions, new betas). Beta features need `-H parallel-beta:<name>`.
- `para config init|show`, `para skill`, `para version`.

Waiting (`--wait`): status changes on stderr; gives up after `--wait-timeout 2h`
but the job keeps running — resume with `task result <id>`, `task group <id>
--wait` or `findall result <id> --wait`. Never re-create a job because a wait
timed out.

JSON args (`--schema`, `--input-json`, `--spec`, `--metadata`, `-d`) accept
inline JSON, `@file.json`, or `-` for stdin. An objective/question of `-`
reads stdin; `--inputs` takes inline, `@file` or `-`.

## Which tool
- Need pages to read yourself → `search` (then `extract` the one that matters).
- Need one answer, fast, with sources → `ask -e low` (or medium).
- Need structured fields with per-field citations, or deep research → `task run`.
- Same question over a list of rows → `task batch`.
- Need a list of entities matching criteria → `entities` (seconds, rough) or
  `findall run` (minutes, verified).
- Need to be told when something changes → `monitor create`.

## Cost (USD)
search $0.001 (turbo/fast) / $0.005 (basic/advanced) + $0.001 per result over
10; images $0.001/$0.005; extract $0.001 per URL; ask $0.01-$0.25; task per
run: lite 0.005, base 0.01, core 0.025, core2x 0.05, pro 0.10, ultra 0.30,
ultra2x 0.60, ultra4x 1.20, ultra8x 2.40 (failed runs free); findall base
$0.25 per run + $0.03 per match (higher tiers cost more); entities $0.005;
monitor $0.003-$0.01 per check.

## Workflows
- Quick lookup: `para search "<objective>" -q "<keywords>" --mode fast -n 5`
  → read excerpts → `para extract <url> --objective "<what you need>"`.
- Read a page: `para extract <url> --full-chars 8000`.
- Lean JSON for scripts: `para search "..." --json --fields url,title,publish_date`.
- Fact with sources: `para ask "..." -e low`.
- Structured research: `para task run "<entity>" --schema @schema.json -p core --wait`.
- Long job: `id=$(para task run - -p ultra < brief.txt)`; later `para task result "$id"`.
- Enrich a list: `para task batch --inputs @rows.jsonl --schema @s.json -p base --format csv`.
- Build a list: `para findall run "<criteria>" -n 20 --wait`, then
  `para findall enrich <id> --schema @cols.json` and `para findall result <id> --wait --format csv`.

## Errors
`parallel error: HTTP <code>: <message> (ref <id>)` + a hint for 401/402/403/422/429.
Validation errors list the field path, e.g. `body.mode: Input should be ...`.
429 and 502/503/504 are retried with backoff (Retry-After honoured).
