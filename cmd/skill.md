# para — Parallel CLI (agent reference)

Agent-facing Parallel from Bash: web search, page extraction, closed-question
decisions, places/shopping/flights/hotels, grounded answers, research tasks, FindAll entity lists and monitors. Markdown on stdout;
usage, warnings, progress and per-URL errors on stderr.

## Setup
Key from https://platform.parallel.ai. `para config init` (prompts or reads
stdin), or export `PARALLEL_API_KEY` (overrides the file). Never put the key
on the command line: argv shows in the process list and the transcript. Profiles: `--config <name>` (env `PARALLEL_CONFIG`,
default `default`) → `~/.parallel-cli/<name>/config.yaml`. `para config show`
masks the key.

## Global
- `--json` (= `--format json`) raw API JSON; `--format md|table|csv|tsv`.
- csv/tsv prefix text cells starting with `= + - @` with `'` (spreadsheet
  safety); use `--json` when exact values matter.
- `--fields url,title,publish_date` projects result rows (dotted paths OK);
  with `--json` it emits a lean array instead of the full response.
- `--timeout 5m` per request; `--verbose` dumps requests/responses to stderr.
- Billed usage prints to stderr as `(usage sku_search=1)` in non-JSON modes.

## Commands
- `para search [objective] [-q query]...` — ranked pages with LLM-ready
  excerpts. The objective says what you need in plain language; `-q` gives
  3-6-word keyword queries (1-3, with different angles). Without `-q`, the
  objective becomes the only query and triggers a stderr warning: pass `-q`.
  Repeating the raw question as both is a common mistake in Parallel's docs.
  `--mode turbo|fast|basic|advanced` (default advanced ~3s; fast ~700ms;
  turbo ~200ms), `-n 10`, `--include-domain a.com,b.com/docs` and/or
  `--exclude-domain ...`, `--after 2026-01-01`, `--country PL`,
  `--max-chars N` (excerpts of all results together; the API has no
  per-result cap on search), `--image-url` / `--favicon-url` (preview image
  and icon of each page), `--as-of 2026-01-01` (pages as of a past date; also
  on extract; Parallel must enable it for the account),
  `--max-age 600` (seconds of cache before a live fetch; min 600),
  `--fetch-timeout 10`, `--no-cache-fallback`, `--session <id>` (reuse the id
  printed on stderr to tie calls of one task together), `--client-model <id>`.
- `para extract <url>...` — page content. No objective → full page markdown
  only. `--mode advanced` clicks, fills forms and paginates towards the
  objective when a page hides content behind them (up to minutes per URL, 5x
  the price); `--links` lists the page's links; `--excerpt-chars N` per page.
  `--objective "..."` and/or `-q ...` → focused excerpts; add `--full`
  (or `--full-chars N`) to also get the page. `--no-excerpts`. Same cache,
  session and budget flags as search. Per-URL failures go to stderr as
  `! <url>: <error_type>`; exit 1 when no URL could be read.
- `para images [objective] [-q ...]` — image search (`--mode fast|advanced`,
  `-n` up to 20, `--country`, `--include-domain`, `--exclude-domain`). md lists image URL + source page + size.
- `para decide [context]` — Decisions API: closed questions about one record,
  answered from web evidence with probabilities in ~1s. `--if
  "[name=]question"` (repeat) gives the probability that it is true;
  `--choice "[name=]question"` with `--option "key=when it applies"` (2+) picks
  one; `--questions json` for the full form (up to 100, `score` rubrics too).
  The record is text, `--state json`, or `--inputs <array|jsonl|lines>` for one
  request per row (`--concurrency 5`; `<name>` and `<name>_p` columns).
  `--after`, `--country`, `--no-excerpts`. No prose or extracted fields: use
  `ask --schema` for those.
- `para places <query>` — `--near "Warsaw" --country PL` or `--lat --lng`;
  `--radius km`, `--open-now`, `--mode fast|advanced`, `-n`.
- `para shopping [objective] [-q ...]` — products with store, price and stock;
  `--country` (market and currency), `--min-price`, `--max-price`,
  `--condition new|used|refurbished|any`, `-n`.
- `para flights <from> <to> --depart YYYY-MM-DD` — airport or metro codes;
  `--return`, `--adults`, `--children`, `--cabin`, `--max-stops 0`,
  `--max-price`, `--currency`, `--airline` / `--exclude-airline`, `--sort`, `-n`.
- `para hotels --near --country --check-in --check-out` — hotels and rentals;
  `--adults`, `--child-age`, `--rooms`, `--type`, `--class 4,5`, `--min-price`,
  `--max-price`, `--min-rating`, `--free-cancellation`, `--currency`, `--sort`, `-n`.
- `para ask <question>` — Responses API: one cited answer from live research.
  `-e low|medium|high|auto` (~5-10s / 15-20s / 30-60s; auto picks low or
  medium), `--stream`, `--max-age 600` (fetch older pages live; default is
  cache only), `--mcp [label=]url`, `--data-source pubmed`,
  `--include-domain` / `--exclude-domain`, `--instructions`, `--schema json`,
  `--previous <response-id>` (follow-up). `Sources:` list after the answer;
  response id on stderr.
- `para task run [input|-]` — Task API run: deep research or enrichment with
  per-field citations. `-p lite|base|core|core2x|pro|ultra|ultra2x|ultra4x|ultra8x`
  (default base); append `-fast` (`base-fast`, `core-fast`) for 3-5x lower
  latency on less fresh data. Output: `--schema <json schema>` (bare schema is wrapped;
  every property is marked required unless you set `required`) or
  `--output "text description"`; neither → auto. `--input-json '{...}'`
  for structured input. `--include-domain/--exclude-domain/--after`,
  `--country`, `--max-age`, `--data-source pubmed,clinical_trials` (free
  connectors), `--paid-data-source` (billed per call), `--mcp [name=]url` (repeat), `--webhook url`, `--metadata json`,
  `--previous <interaction-id>`, `--progress` (progress events on stderr),
  `--wait`. Without `--wait` prints the run id. Markdown lists each basis
  field's confidence beside its name, including fields without citations.
  `para task result <id>` waits and prints; `task get <id>` status only;
  `task events <id>` progress stream; `task input <id>`.
- `para task batch --inputs <array|jsonl|lines>` — one spec over many inputs
  (task group, ≤1000 per request, chunked). Same `-p/--schema/--output`.
  Waits by default and prints one row per input (JSON output keys become
  columns) — use `--format csv`. `--wait=false` prints the taskgroup id;
  `para task group <id> [--wait]` resumes. Status checks start 1s apart and
  slow down to `--poll 10s`; lower it for less delay on long runs.
- `para findall run [objective]` — FindAll (beta): a verified list of
  entities. Spec: drafted from the objective (shown on stderr), or
  `--entity companies --condition "name=description"` (repeat), or
  `--spec @spec.json` (from `para findall ingest "<objective>" --json`).
  `-g base|core|pro|preview` (default core), `-n 10` matches, `--exclude name[=url]`,
  `--wait`. Start with `-g preview` to validate criteria on 5-10 candidates.
  `findall result <id> [--wait] [--all]` (matches; `--all` = every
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
  any endpoint (memory under `/v1beta/memory/...`, new betas). Beta features need `-H parallel-beta:<name>`.
- `para config init|show`, `para skill`, `para version`.

Waiting (`--wait`): status changes on stderr; gives up after `--wait-timeout 2h`
but the job keeps running — resume with `task result <id>`, `task group <id>
--wait` or `findall result <id> --wait`. Never re-create a job because a wait
timed out.

JSON args (`--schema`, `--input-json`, `--spec`, `--metadata`, `-d`) accept
inline JSON, `@file.json`, or `-` for stdin. An objective/question of `-`
reads stdin; `--inputs` takes inline, `@file` or `-`.

## Which tool
Pick the product first.
- Run the loop and read pages yourself → `search`, then `extract` the one or
  two pages that matter. A fact absent from excerpts is not "not found":
  extract the page or make a narrower search before concluding.
- One cited answer while you wait (~5-60s) → `ask` (`-e low` simple fact,
  `medium` multi-hop, `high` synthesis); comparable to an answer API call.
  With `--schema` it returns structured fields: `ask --schema -e medium` is the
  counterpart of `exa search --type deep --schema`, not `task`.
- A verdict from fixed options (same company? qualifies? still true?) →
  `decide`: fastest and cheapest per record. Send rows with a low top
  probability to `ask --schema -e medium` or a person.
- Something to buy, visit or book → `shopping`, `places`, `flights`, `hotels`.
- Per-field citations and confidence, many rows, or background research →
  `task run` / `task batch`. Accuracy-first and slow by design; when a caller
  is waiting use `ask`, or a `-fast` processor.
- Starting set of companies or people in seconds → `entities`; prioritize
  recall, keep the objective broad, request extra rows and filter afterwards.
- A list checked against conditions → `findall run`.
- Be told when something changes → `monitor create`.

## Shaping a request
Search / extract:
- Give search both: a standalone objective (goal, context, source/freshness
  needs) and 1-3 `-q` keyword queries of 3-6 words. Vary aliases or angles;
  do not repeat the raw question in both fields.
- Split complex questions into focused searches; run independent ones in
  parallel, then follow up on gaps.
- Start with `fast`; `basic` for longer excerpts; `advanced` for hard,
  multi-source questions. `turbo` supports English and Japanese queries;
  use `basic` or `advanced` for broader multilingual coverage.
- Reuse one `--session` across search/extract for one task; start a new one
  per task. Extract without an objective or `-q` returns full page markdown.

Task:
- Choose by complexity: `lite` ~2 fields, `base` ~5, `core` ~10 cross-checked
  fields, `pro` ~20 exploratory fields, `ultra` and above for deep research.
  These are guidelines; complex fields need more capacity. Quality problems
  near a field limit → go up a tier.
- Uniquely identify the entity: company name AND website, person AND profile
  URL. A name alone risks a mix-up.
- Keep schemas flat, names specific (`ceo_name`, not `name`). Field
  `description` carries entity, instructions, period, format (YYYY-MM-DD)
  and fallback ("If unavailable, return null"). Global requirements can go
  in the top-level description. Do not add reasoning/confidence fields:
  the basis carries them.
- Read per-field basis: citations, reasoning, confidence (high/medium/low,
  sometimes unavailable). Treat low as unestablished; check medium when
  accuracy matters.
- Median execution ~45s (`lite`) to ~4min (`ultra`), plus queue time.

FindAll:
- Start with `-g preview`: evaluate 5-10 candidates to validate criteria and
  estimate matches; candidates are not guaranteed matches.
- `base`: broad, common criteria, under 20 matches. `core`: fairly specific,
  20-50 matches. `pro`: rare or highly specific criteria.
- Zero/few matches or early termination → consider a stronger generator
  before rewriting the query; the candidate pool may be too small.
- More matches from one run → `findall extend` (no second fixed fee).
  Enrichment is billed per match at the task processor's price.

## Comparing para with another tool
- Compare like with like: search/search, `ask`/answer API, `task`/research
  agent, at comparable cost. Configure each per its own docs.
- Same questions, prompt, budget and grader; only the tool differs.
- Build ground truth independently; keep it out of prompts.
- Repeat configurations (at least 3 runs); report spread, failures and
  timeouts. Count failures as misses.
- Read full traces before trusting scores. Evaluation guide:
  https://docs.parallel.ai/search/evaluating-search

## Cost (USD)
search $0.001 (turbo/fast) / $0.005 (basic/advanced) + $0.001 per result over
10; images and places $0.001 (fast) / $0.005 (advanced); shopping, flights,
hotels $0.005; decide $0.001 per record; extract $0.001 per URL ($0.005
advanced); ask $0.01-$0.25; task per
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
- Screen a list: `para decide --inputs @rows.jsonl --questions @q.json --format csv`.
- Long job: `id=$(para task run - -p ultra < brief.txt)`; later `para task result "$id"`.
- Enrich a list: `para task batch --inputs @rows.jsonl --schema @s.json -p base --format csv`.
- Build a list: `para findall run "<criteria>" -n 20 --wait`, then
  `para findall enrich <id> --schema @cols.json` and `para findall result <id> --wait --format csv`.

## Errors
`parallel error: HTTP <code>: <message> (ref <id>)` + a hint for 401/402/403/422/429.
Validation errors list the field path, e.g. `body.mode: Input should be ...`.
429 is retried for every request, 502/503/504 only for reads (GET), with
backoff (Retry-After honoured). A POST is not repeated after a gateway error,
so a run is never started twice.
