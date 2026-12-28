package cmd

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// webFlags are the knobs shared by search and extract: excerpt budgets, the
// cache policy and the session that ties calls of one task together.
type webFlags struct {
	queries      []string
	maxChars     int
	excerptChars int
	maxAge       int
	fetchTimeout float64
	noFallback   bool
	asOf         string
	session      string
	clientModel  string
}

func (f *webFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringArrayVarP(&f.queries, "query", "q", nil, "keyword query, 3-6 words (repeat; 2-3 work best)")
	fl.IntVar(&f.maxChars, "max-chars", 0, "cap total excerpt characters across all results")
	fl.IntVar(&f.excerptChars, "excerpt-chars", 0, "cap excerpt characters per page")
	fl.IntVar(&f.maxAge, "max-age", 0, "max cache age in seconds before a live fetch (min 600)")
	fl.Float64Var(&f.fetchTimeout, "fetch-timeout", 0, "live-fetch timeout in seconds")
	fl.BoolVar(&f.noFallback, "no-cache-fallback", false, "error instead of serving stale cache when a live fetch fails")
	fl.StringVar(&f.asOf, "as-of", "", "pages as they were at this past date or timestamp (Lookback; Parallel enables it per account)")
	fl.StringVar(&f.session, "session", "", "session id from an earlier search/extract (better context across calls)")
	fl.StringVar(&f.clientModel, "client-model", "", "model consuming the results, e.g. claude-opus-5-5 (tailors defaults)")
}

// apply sets the top-level fields and returns advanced_settings, which the
// caller extends and attaches only when non-empty.
func (f *webFlags) apply(body map[string]any) map[string]any {
	adv := map[string]any{}
	if f.maxChars > 0 {
		body["max_chars_total"] = f.maxChars
	}
	if f.session != "" {
		body["session_id"] = f.session
	}
	if f.clientModel != "" {
		body["client_model"] = f.clientModel
	}
	if f.excerptChars > 0 {
		adv["excerpt_settings"] = map[string]any{"max_chars_per_result": f.excerptChars}
	}
	fp := map[string]any{}
	if f.maxAge > 0 {
		fp["max_age_seconds"] = f.maxAge
	}
	if f.fetchTimeout > 0 {
		fp["timeout_seconds"] = f.fetchTimeout
	}
	if f.noFallback {
		fp["disable_cache_fallback"] = true
	}
	if f.asOf != "" {
		fp["as_of"] = f.asOf
	}
	if len(fp) > 0 {
		adv["fetch_policy"] = fp
	}
	return adv
}

// dataSourceFlags enable partner data connectors (task, ask).
type dataSourceFlags struct {
	free []string
	paid []string
}

func (d *dataSourceFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringSliceVar(&d.free, "data-source", nil, "free data connector, e.g. pubmed, clinical_trials (repeat or comma-separate)")
	fl.StringSliceVar(&d.paid, "paid-data-source", nil, "pay-per-use data connector, billed per call on top of the request, e.g. carbonarc")
}

func (d *dataSourceFlags) build() map[string]any {
	ds := map[string]any{}
	if len(d.free) > 0 {
		ds["free"] = d.free
	}
	if len(d.paid) > 0 {
		ds["pay_per_use"] = d.paid
	}
	if len(ds) == 0 {
		return nil
	}
	return ds
}

// sourceFlags filter by domain and date (search, task, ask).
type sourceFlags struct {
	include []string
	exclude []string
	after   string
}

func (s *sourceFlags) register(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringSliceVar(&s.include, "include-domain", nil, "only these domains or domain/path prefixes (repeat or comma-separate)")
	fl.StringSliceVar(&s.exclude, "exclude-domain", nil, "never these domains, also inside --include-domain")
	fl.StringVar(&s.after, "after", "", "only content published on/after this date (YYYY-MM-DD)")
}

func (s *sourceFlags) policy() (map[string]any, error) {
	if s.after != "" && !dateOnly(s.after) {
		return nil, fmt.Errorf("--after wants YYYY-MM-DD, got %q", s.after)
	}
	p := map[string]any{}
	if len(s.include) > 0 {
		p["include_domains"] = s.include
	}
	if len(s.exclude) > 0 {
		p["exclude_domains"] = s.exclude
	}
	if s.after != "" {
		p["after_date"] = s.after
	}
	if len(p) == 0 {
		return nil, nil
	}
	return p, nil
}

func dateOnly(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i, c := range s {
		if i != 4 && i != 7 && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

var (
	searchWeb     webFlags
	searchSources sourceFlags
	searchMode    string
	searchNum     int
	searchCountry string
	searchImage   bool
	searchFavicon bool

	extractWeb       webFlags
	extractObjective string
	extractFull      bool
	extractFullChars int
	extractNoExcerpt bool
	extractMode      string
	extractLinks     bool

	imagesMode    string
	imagesNum     int
	imagesQueries []string
	imagesCountry string
	imagesInclude []string
	imagesExclude []string
)

// queriesFor returns the explicit -q queries, or the objective itself when
// none were given (the API needs at least one).
func queriesFor(objective string, qs []string) []string {
	if len(qs) > 0 {
		return qs
	}
	if objective == "" {
		return nil
	}
	return []string{objective}
}

func buildSearchBody(objective string) (map[string]any, error) {
	qs := queriesFor(objective, searchWeb.queries)
	if len(qs) == 0 {
		return nil, fmt.Errorf("give an objective or at least one -q query")
	}
	body := map[string]any{"search_queries": qs}
	if objective != "" {
		body["objective"] = objective
	}
	if searchMode != "" {
		body["mode"] = searchMode
	}
	if searchImage {
		body["include_image_url"] = true
	}
	if searchFavicon {
		body["include_favicon_url"] = true
	}
	adv := searchWeb.apply(body)
	// The API ignores a per-result cap on search and answers with a warning.
	delete(adv, "excerpt_settings")
	sp, err := searchSources.policy()
	if err != nil {
		return nil, err
	}
	if sp != nil {
		adv["source_policy"] = sp
	}
	if searchNum > 0 {
		adv["max_results"] = searchNum
	}
	if searchCountry != "" {
		adv["location"] = strings.ToUpper(searchCountry)
	}
	if len(adv) > 0 {
		body["advanced_settings"] = adv
	}
	return body, nil
}

var resultCols = []string{"title", "url", "publish_date"}

// printResults renders a /v1/search or /v1/extract response.
func printResults(raw []byte) error {
	v, err := decodeObject(raw)
	if err != nil {
		return err
	}
	warnings(v)
	reportExtractErrors(v)
	results := objects(v["results"])
	switch format() {
	case "json":
		if len(fieldsFlag) == 0 {
			return writeJSON(stdout, v)
		}
		return emitRows(results, nil)
	case "table", "csv", "tsv":
		for _, r := range results {
			r["title"] = oneLine(str(r, "title"))
		}
		return emitRows(results, resultCols)
	}
	if len(fieldsFlag) > 0 {
		return emitRows(results, nil)
	}
	writeResultsMarkdown(stdout, results)
	if id := str(v, "session_id"); id != "" {
		fmt.Fprintf(stderr, "(session %s)\n", id)
	}
	usageFooter(v)
	return nil
}

func reportExtractErrors(v map[string]any) {
	for _, e := range objects(v["errors"]) {
		msg := str(e, "error_type")
		if code := str(e, "http_status_code"); code != "" {
			msg += " (HTTP " + code + ")"
		}
		fmt.Fprintf(stderr, "! %s: %s\n", str(e, "url"), msg)
	}
}

func writeResultsMarkdown(w io.Writer, results []map[string]any) {
	if len(results) == 0 {
		fmt.Fprintln(w, "_No results._")
		return
	}
	for i, r := range results {
		title := str(r, "title")
		if title == "" {
			title = str(r, "url")
		}
		fmt.Fprintf(w, "### %d. %s\n", i+1, oneLine(title))
		meta := []string{str(r, "url")}
		if d := str(r, "publish_date"); d != "" {
			if len(d) >= 10 {
				d = d[:10]
			}
			meta = append(meta, d)
		}
		fmt.Fprintln(w, strings.Join(meta, " · "))
		for _, f := range [][2]string{{"final_url", "read from"}, {"image_url", "image"}, {"favicon_url", "icon"}} {
			if u := str(r, f[0]); u != "" {
				fmt.Fprintf(w, "%s: %s\n", f[1], u)
			}
		}
		if ex, ok := r["excerpts"].([]any); ok && len(ex) > 0 {
			fmt.Fprintln(w)
			for _, e := range ex {
				if s, ok := e.(string); ok && strings.TrimSpace(s) != "" {
					fmt.Fprintln(w, quote(strings.TrimSpace(s)))
				}
			}
		}
		if t := strings.TrimSpace(str(r, "full_content")); t != "" {
			fmt.Fprintf(w, "\n%s\n", t)
		}
		if links, ok := r["links"].([]any); ok {
			fmt.Fprintf(w, "\nLinks (%d):\n", len(links))
			for _, l := range links {
				fmt.Fprintf(w, "- %v\n", l)
			}
		}
		fmt.Fprintln(w)
	}
}

// quote renders a multi-line excerpt as a Markdown blockquote.
func quote(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight("> "+l, " ")
	}
	return strings.Join(lines, "\n")
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// allFailed errors when extract returned no page at all, so a script sees a
// non-zero exit instead of empty output.
func allFailed(raw []byte) error {
	v, err := decodeObject(raw)
	if err != nil {
		return err
	}
	if len(objects(v["results"])) == 0 && len(objects(v["errors"])) > 0 {
		return fmt.Errorf("no URL could be extracted")
	}
	return nil
}

var searchCmd = &cobra.Command{
	Use:   "search [objective]",
	Short: "Search the web: ranked pages with LLM-ready excerpts",
	Example: `  para search "latest Go release and its headline features" -q "go release notes" -q "golang 1.27"
  para search "vector database benchmarks 2026" --mode fast -n 5 --include-domain arxiv.org,github.com
  para search -q "parallel web systems funding" --after 2026-01-01 --format table`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body, err := buildSearchBody(objective)
		if err != nil {
			return err
		}
		if objective != "" && len(searchWeb.queries) == 0 {
			fmt.Fprintln(stderr, "warning: objective sent as the only query; add 1-3 short -q keyword queries")
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Post(ctx, "/v1/search", body)
		if err != nil {
			return err
		}
		return printResults(raw)
	},
}

var extractCmd = &cobra.Command{
	Use:   "extract <url>...",
	Short: "Get page content: excerpts focused on an objective, or full markdown",
	Example: `  para extract https://go.dev/doc/effective_go --full --full-chars 8000
  para extract https://example.com/pricing --objective "plan prices and limits"
  para extract https://a.example https://b.example -q "rate limits" --max-age 600`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		body := map[string]any{"urls": args}
		if extractObjective != "" {
			body["objective"] = extractObjective
		}
		if len(extractWeb.queries) > 0 {
			body["search_queries"] = extractWeb.queries
		}
		if extractMode != "" {
			body["mode"] = extractMode
		}
		// Advanced mode clicks and paginates: minutes per page, by the docs.
		if extractMode == "advanced" && !cmd.Flags().Changed("timeout") {
			timeout = 10 * time.Minute
		}
		adv := extractWeb.apply(body)
		if extractLinks {
			adv["links"] = true
		}
		// Without an objective there is nothing to focus excerpts on: they come
		// back as page chrome, so the default is the full page alone.
		unfocused := extractObjective == "" && len(extractWeb.queries) == 0
		full := extractFull || extractFullChars > 0 || unfocused
		if unfocused {
			quietWarnings = append(quietWarnings, "Neither objective nor search_queries")
			if extractWeb.excerptChars == 0 {
				extractNoExcerpt = true
			}
		}
		if full {
			if extractFullChars > 0 {
				adv["full_content"] = map[string]any{"max_chars_per_result": extractFullChars}
			} else {
				adv["full_content"] = true
			}
		}
		if extractNoExcerpt {
			if !full {
				return fmt.Errorf("--no-excerpts needs --full (or no objective)")
			}
			adv["excerpt_settings"] = map[string]any{"max_chars_per_result": 0}
		}
		if len(adv) > 0 {
			body["advanced_settings"] = adv
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Post(ctx, "/v1/extract", body)
		if err != nil {
			return err
		}
		if err := printResults(raw); err != nil {
			return err
		}
		return allFailed(raw)
	},
}

var imagesCmd = &cobra.Command{
	Use:   "images [objective]",
	Short: "Search the web for images (up to 20 per request)",
	Example: `  para images "brutalist concrete libraries" -n 10
  para images "Kyiv metro station mosaics" -q "Zoloti Vorota mosaic" --mode advanced --format table`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		qs := queriesFor(objective, imagesQueries)
		if len(qs) == 0 {
			return fmt.Errorf("give an objective or at least one -q query")
		}
		body := map[string]any{"search_queries": qs}
		if objective != "" {
			body["objective"] = objective
		}
		if imagesMode != "" {
			body["mode"] = imagesMode
		}
		adv := map[string]any{}
		if imagesNum > 0 {
			adv["max_results"] = imagesNum
		}
		if imagesCountry != "" {
			adv["location"] = strings.ToUpper(imagesCountry)
		}
		sources := sourceFlags{include: imagesInclude, exclude: imagesExclude}
		if sp, _ := sources.policy(); sp != nil {
			adv["source_policy"] = sp
		}
		if len(adv) > 0 {
			body["advanced_settings"] = adv
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Post(ctx, "/v1/images/search", body)
		if err != nil {
			return err
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		warnings(v)
		rows := objects(v["results"])
		if format() == "json" && len(fieldsFlag) == 0 {
			return writeJSON(stdout, v)
		}
		if format() == "md" && len(fieldsFlag) == 0 {
			if len(rows) == 0 {
				fmt.Fprintln(stdout, "_No results._")
			}
			for i, r := range rows {
				size := ""
				if w := str(r, "width"); w != "" {
					size = " · " + w + "×" + str(r, "height")
				}
				fmt.Fprintf(stdout, "%d. %s\n   %s\n   from %s%s\n", i+1, oneLine(str(r, "title")), str(r, "image_url"), str(r, "source_page_url"), size)
			}
			usageFooter(v)
			return nil
		}
		return emitRows(rows, []string{"title", "image_url", "source_page_url", "width", "height"})
	},
}

func init() {
	searchWeb.register(searchCmd)
	searchSources.register(searchCmd)
	fl := searchCmd.Flags()
	fl.StringVar(&searchMode, "mode", "", "turbo (~200ms), fast (~700ms), basic, advanced (default, ~3s)")
	fl.IntVarP(&searchNum, "num", "n", 0, "max results (API default 10; each extra result is billed)")
	fl.StringVar(&searchCountry, "country", "", "two-letter country code for geo-targeted results, e.g. PL")

	fl.BoolVar(&searchImage, "image-url", false, "add each page's preview image URL")
	fl.BoolVar(&searchFavicon, "favicon-url", false, "add each page's icon URL")
	fl.MarkDeprecated("excerpt-chars", "the search API ignores it; use --max-chars for the total")

	extractWeb.register(extractCmd)
	efl := extractCmd.Flags()
	efl.StringVar(&extractObjective, "objective", "", "what you need from the pages; focuses the excerpts")
	efl.BoolVar(&extractFull, "full", false, "include full page content as markdown (default when no objective/-q)")
	efl.IntVar(&extractFullChars, "full-chars", 0, "cap full content per page at N characters (implies --full)")
	efl.StringVar(&extractMode, "mode", "", "fast (default), or advanced: clicks, fills forms and paginates towards --objective (up to minutes, 5x price)")
	efl.BoolVar(&extractLinks, "links", false, "list each page's links (up to 512)")
	efl.BoolVar(&extractNoExcerpt, "no-excerpts", false, "full content only, no excerpts")

	ifl := imagesCmd.Flags()
	ifl.StringArrayVarP(&imagesQueries, "query", "q", nil, "keyword query (repeat)")
	ifl.StringVar(&imagesMode, "mode", "", "fast or advanced (default)")
	ifl.IntVarP(&imagesNum, "num", "n", 0, "max results (up to 20)")
	ifl.StringVar(&imagesCountry, "country", "", "two-letter country code, e.g. US")

	ifl.StringSliceVar(&imagesInclude, "include-domain", nil, "only images on pages of these domains (repeat or comma-separate)")
	ifl.StringSliceVar(&imagesExclude, "exclude-domain", nil, "never images from these domains")

	rootCmd.AddCommand(searchCmd, extractCmd, imagesCmd)
}
