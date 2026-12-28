# parallel-cli (`para`)

[![CI](https://github.com/iamnikolie/parallel-cli/actions/workflows/ci.yml/badge.svg)](https://github.com/iamnikolie/parallel-cli/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/iamnikolie/parallel-cli.svg)](https://pkg.go.dev/github.com/iamnikolie/parallel-cli)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

An agent-facing CLI for the [Parallel](https://parallel.ai) web API. It replaces
the Parallel MCP servers inside Claude Code and other agent workflows: the agent
runs `para <command>` from Bash and reads token-lean Markdown (`--json`/`--format`
for machines). One static binary, no runtime.

Covers the API surface: Search, Extract, Image Search, Decisions (closed
questions with probabilities), Places, Shopping, Flights and Hotels search,
Responses (grounded answers), the Task API (single runs, progress events, task-group batches),
FindAll and Entity Search, Monitors, and a raw `para api` passthrough for
memory and anything newer.

Sibling of [`exa-cli`](https://github.com/iamnikolie/exa-cli),
[`fibery-cli`](https://github.com/iamnikolie/fibery-cli),
[`gitlab-cli`](https://github.com/iamnikolie/gitlab-cli) and
[`dziga`](https://github.com/iamnikolie/dziga): same doctrine — plain text on
stdout, nothing costs context until it is called.

> Unofficial, community-built tool. Not affiliated with, endorsed by, or supported by Parallel Web Systems.

## Install

**Homebrew:**

```bash
brew trust iamnikolie/tap   # Homebrew 6 refuses untrusted third-party taps
brew tap iamnikolie/tap
brew install iamnikolie/tap/parallel-cli
```

**Prebuilt binary** — download the archive for your platform from
[Releases](https://github.com/iamnikolie/parallel-cli/releases), then:

```bash
tar xzf parallel-cli_*_darwin_arm64.tar.gz
sudo mv para /usr/local/bin/
```

**With Go** (1.23+) — `go install` names the binary after the module, so rename it:

```bash
go install github.com/iamnikolie/parallel-cli@latest
mv "$(go env GOPATH)/bin/parallel-cli" "$(go env GOPATH)/bin/para"
```

**From source** — `make install` symlinks the binary, so a later `make build`
updates the installed CLI without reinstalling:

```bash
git clone https://github.com/iamnikolie/parallel-cli.git
cd parallel-cli
make install        # symlink → ~/.local/bin/para
```

Check what you got with `para version`.

> The binary is called `para`, not `parallel`, so it never shadows GNU parallel.

## Setup

Get an API key at [platform.parallel.ai](https://platform.parallel.ai), then either:

```bash
para config init                 # paste the key when prompted (or pipe it on stdin)
export PARALLEL_API_KEY=...      # or use the env var; it overrides the saved key
```

The key is stored in `~/.parallel-cli/default/config.yaml` (mode 0600). Keep several
keys apart with profiles: `para --config work config init`, then
`para --config work search ...` or `PARALLEL_CONFIG=work`.

## Usage

```bash
# Search: objective in plain language, keyword queries with -q
para search "latest Go release and its headline features" -q "go 1.27 release notes" --mode fast -n 5
para search -q "parallel web systems funding" --after 2026-01-01 --format table

# Page content: full markdown, or excerpts focused on an objective
para extract https://go.dev/blog/go1.27 --full-chars 8000
para extract https://example.com/pricing --objective "plan prices and limits"

# Grounded answer with sources (Responses API)
para ask "What is the latest stable Go version?" -e low
para ask "How have G7 corporate tax rates shifted since 2020?" -e high --stream

# Closed questions answered with probabilities, one record or many
para decide "Clay, https://www.clay.com" --if "has_cli=Does Clay offer an official CLI?"
para decide --inputs @rows.jsonl --questions @questions.json --format csv

# Live listings
para places "ramen" --near Warsaw --country PL --open-now
para shopping -q "Sony WH-1000XM6" --country PL -n 5
para flights WAW LIS --depart 2027-02-10 --return 2027-02-17 --max-stops 0
para hotels --near Lisbon --country PT --check-in 2027-02-10 --check-out 2027-02-12

# Research task with a schema and per-field citations
para task run "Stripe" --schema '{"type":"object","properties":{"ceo":{"type":"string"},"hq_city":{"type":"string"}}}' -p lite --wait
id=$(para task run - -p ultra < brief.txt); para task result "$id"

# Same question over many rows (task group) → CSV
printf 'Adyen\nMollie\n' | para task batch --inputs - --output "HQ country" -p lite --format csv

# Lists of entities (validate FindAll criteria with preview first)
para entities "fintech companies in Warsaw" -n 20
para findall run "AI startups headquartered in Kraków" -g preview -n 10 --wait

# Monitors
para monitor create "New funding rounds for Polish AI startups" --frequency 1d
para monitor events <monitor-id>

# Anything else, raw
para api POST /v1beta/memory/retrieve -d '{"memory_scope_key":"acme"}'
```

Output formats: Markdown by default; `--json` for the raw API response;
`--format table|csv|tsv` for rows; `--fields url,title` to pick fields (dotted
paths allowed). CSV/TSV prefix text cells that start with `= + - @` with a
`'` so a spreadsheet does not run them as formulas; use `--json` for exact
values. Usage (`(usage sku_search=1)`), warnings, progress and per-URL
errors go to stderr, so `x=$(para ...)` stays clean.

Search works best with an objective plus 1-3 `-q` keyword queries of 3-6
words each, varying aliases or angles. An objective without `-q` still works
but warns on stderr. `turbo` supports English and Japanese; use `basic` or
`advanced` for broader multilingual coverage. Task Markdown lists confidence
beside each research-basis field, including fields without citations.

`para skill` prints the full agent reference — every command, flag, cost and
workflow. Paste it into an agent's instructions, or point the agent at it.

## Use from Claude Code

Add to your `CLAUDE.md` (or a skill):

```markdown
Web research: use the `para` CLI via Bash. Run `para skill` once for the reference.
Default: `para search "<objective>" -q "<keywords>" --mode fast -n 5`;
read a page with `para extract <url> --objective "<what you need>"`.
```

## Exa or Parallel?

This CLI has a sibling for the other agent-search API: [`exa-cli`](https://github.com/iamnikolie/exa-cli)
(`exa`) and [`parallel-cli`](https://github.com/iamnikolie/parallel-cli) (`para`) share
flags, output formats and profiles, so an agent can use both side by side and compare.

**Which to reach for**

| Need | Better fit |
|---|---|
| General web search, highest recall per call | `exa search` |
| Cheap, fast search at volume | `para search --mode fast` (~0.6 s, $0.001) |
| One cited answer, fast | `exa answer` (fastest, cheapest) or `para ask -e low` |
| Structured research with per-field citations | `para task run --schema` (or `exa agent run`) |
| Pick one of fixed answers per row, ~1 s each | `para decide --inputs` ($0.001) |
| Structured answer while you wait | `exa search --type deep --schema` or `para ask --schema -e medium` |
| Researched fields over many rows | `para task batch` (`-p base-fast` when in a hurry) |
| A verified list of companies or people | `para findall` / `para entities` |
| Watch the web for changes | `para monitor` |
| Pages similar to a URL, code examples | `exa similar`, `exa code` |

**Our check (2026-10-21).** 30 random [SimpleQA](https://openai.com/index/introducing-simpleqa/)
questions, both CLIs at default settings, graded by hand, latency at 5 concurrent requests:

| Command | Correct | p50 | p90 | $ / call |
|---|---|---|---|---|
| `exa search -n 5 --dynamic=false` (gold answer in top 5) | 29/30 | 1.8 s | 3.1 s | 0.007 |
| `exa search -n 5` (dynamic highlights, the default) | 29/30 | 1.8 s | 2.2 s | 0.007 |
| `para search --mode fast -n 5` | 25/30 | 0.6 s | 0.7 s | 0.001 |
| `para search -n 5` (advanced) | 26/30 | 2.9 s | 4.0 s | 0.005 |
| `exa answer` | 29/30 | 1.4 s | 1.5 s | 0.005 |
| `para ask -e low` | 30/30 | 3.3 s | 5.9 s | 0.010 |

Exa returned ~20% more excerpt text per search than Parallel, which helps its
recall; with dynamic highlights (exa-cli's default) it kept 29/30 on about half
the text (median 2.9k vs 5.4k characters). Thirty
questions is a small sample (±~8 points), SimpleQA facts are easy and likely
indexed, and nothing here tests fresh news or multi-hop research.

**Independent benchmark.** The [Artificial Analysis Search Index](https://artificialanalysis.ai/agents/search-api)
runs one fixed agent and swaps only the search provider (DeepSearchQA, BrowseComp,
AA-Omniscience). As of October 2026: Exa auto with dynamic highlights 80, Exa lite 79,
Parallel advanced 75, Parallel basic 73, Parallel turbo 67. Vendor pages quote
older runs of the same index; check the live leaderboard before deciding.

## Development

```bash
make build    # ./para
make test     # go test ./... — never touches the network
make vet fmt
```

See [CONTRIBUTING.md](CONTRIBUTING.md). Security reports: [SECURITY.md](SECURITY.md).

## License

MIT — see [LICENSE](LICENSE).
