package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/iamnikolie/parallel-cli/internal/client"
	"github.com/iamnikolie/parallel-cli/internal/render"
	"github.com/spf13/cobra"
)

// FindAll builds verified lists of entities: ingest turns an objective into a
// spec (entity type + match conditions), run generates and checks candidates.
// Every FindAll call is beta and carries the findall header.

const betaFindAll = "findall-2025-09-15"

func findallHdr() map[string]string { return map[string]string{"parallel-beta": betaFindAll} }

var (
	faEntityType string
	faConditions []string
	faGenerator  string
	faLimit      int
	faExclude    []string
	faSpec       string
	faMetadata   string
	faWait       bool
	faEnrichProc string
	faEnrich     string
	faMore       int
	faAll        bool

	entType  string
	entLimit int
)

func findallPath(id, tail string) string {
	p := "/v1beta/findall/runs/" + url.PathEscape(id)
	if tail != "" {
		p += "/" + tail
	}
	return p
}

func findallDo(cmd *cobra.Command, method, path string, body any) (map[string]any, error) {
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	raw, err := cli.Do(ctx, client.Request{Method: method, Path: path, Body: body, Headers: findallHdr()})
	if err != nil {
		return nil, err
	}
	return decodeObject(raw)
}

// ingest asks the API to draft a spec from a plain-language objective.
func ingest(cmd *cobra.Command, objective string) (map[string]any, error) {
	return findallDo(cmd, http.MethodPost, "/v1beta/findall/ingest", map[string]any{"objective": objective})
}

// buildFindAllBody assembles the run spec. --spec supplies a full spec; else
// --entity and --condition do; else the objective is ingested first.
func buildFindAllBody(cmd *cobra.Command, objective string) (map[string]any, error) {
	var spec map[string]any
	switch {
	case faSpec != "":
		raw, err := readJSONArg("spec", faSpec)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, fmt.Errorf("--spec: %w", err)
		}
	case faEntityType != "" || len(faConditions) > 0:
		if faEntityType == "" || len(faConditions) == 0 {
			return nil, fmt.Errorf("--entity and --condition go together (or omit both to draft the spec from the objective)")
		}
		conds := make([]map[string]any, len(faConditions))
		for i, c := range faConditions {
			name, desc, ok := strings.Cut(c, "=")
			if !ok {
				name, desc = fmt.Sprintf("condition_%d", i+1), c
			}
			conds[i] = map[string]any{"name": strings.TrimSpace(name), "description": strings.TrimSpace(desc)}
		}
		spec = map[string]any{"objective": objective, "entity_type": faEntityType, "match_conditions": conds}
	default:
		if objective == "" {
			return nil, fmt.Errorf("give an objective")
		}
		var err error
		spec, err = ingest(cmd, objective)
		if err != nil {
			return nil, fmt.Errorf("draft spec: %w", err)
		}
		fmt.Fprintf(stderr, "spec: %s; %d conditions\n", str(spec, "entity_type"), len(objects(spec["match_conditions"])))
		for _, c := range objects(spec["match_conditions"]) {
			fmt.Fprintf(stderr, "  - %s: %s\n", str(c, "name"), str(c, "description"))
		}
	}
	if objective != "" {
		spec["objective"] = objective
	}
	delete(spec, "enrichments")
	spec["generator"] = faGenerator
	spec["match_limit"] = faLimit
	if len(faExclude) > 0 {
		ex := make([]map[string]any, len(faExclude))
		for i, e := range faExclude {
			name, u, ok := strings.Cut(e, "=")
			if !ok {
				name, u = e, e
			}
			ex[i] = map[string]any{"name": name, "url": u}
		}
		spec["exclude_list"] = ex
	}
	if faMetadata != "" {
		md, err := readJSONArg("metadata", faMetadata)
		if err != nil {
			return nil, err
		}
		spec["metadata"] = md
	}
	return spec, nil
}

func findallLine(run map[string]any) string {
	return fmt.Sprintf("**findall:** %s · %s · %s · generated %s, matched %s",
		str(run, "findall_id"), str(run, "generator"), str(run, "status.status"),
		orZero(str(run, "status.metrics.generated_candidates_count")), orZero(str(run, "status.metrics.matched_candidates_count")))
}

func orZero(s string) string {
	if s == "" {
		return "0"
	}
	return s
}

func waitFindAll(cmd *cobra.Command, id string) (map[string]any, error) {
	deadline := time.Now().Add(waitMax)
	last := ""
	for {
		run, err := findallDo(cmd, http.MethodGet, findallPath(id, ""), nil)
		if err != nil {
			return nil, err
		}
		line := str(run, "status.status") + " · matched " + orZero(str(run, "status.metrics.matched_candidates_count"))
		if line != last {
			fmt.Fprintf(stderr, "findall %s: %s\n", id, line)
			last = line
		}
		if str(run, "status.is_active") == "false" {
			return run, nil
		}
		if waitMax > 0 && time.Now().After(deadline) {
			return nil, fmt.Errorf("findall %s still active after %s; resume with: para findall result %s --wait", id, waitMax, id)
		}
		select {
		case <-cmd.Context().Done():
			return nil, cmd.Context().Err()
		case <-time.After(pollEvery):
		}
	}
}

// printFindAllResult lists matched candidates (all with --all), one row each,
// with match/enrichment output fields as columns.
func printFindAllResult(cmd *cobra.Command, id string) error {
	v, err := findallDo(cmd, http.MethodGet, findallPath(id, "result"), nil)
	if err != nil {
		return err
	}
	if format() == "json" && len(fieldsFlag) == 0 {
		return writeJSON(stdout, v)
	}
	var cands []map[string]any
	for _, c := range objects(v["candidates"]) {
		if faAll || str(c, "match_status") == "matched" {
			cands = append(cands, c)
		}
	}
	if format() == "md" && len(fieldsFlag) == 0 {
		if run, ok := v["run"].(map[string]any); ok {
			fmt.Fprintln(stdout, findallLine(run))
			fmt.Fprintln(stdout)
		}
		writeCandidates(stdout, cands)
		return nil
	}
	cols := []string{"name", "url", "match_status", "description"}
	seen := map[string]bool{}
	rows := make([]map[string]any, len(cands))
	for i, c := range cands {
		row := map[string]any{}
		for _, k := range cols {
			row[k] = c[k]
		}
		if out, ok := c["output"].(map[string]any); ok {
			keys := make([]string, 0, len(out))
			for k := range out {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				row[k] = outputValue(out[k])
				if !seen[k] {
					seen[k] = true
					cols = append(cols, k)
				}
			}
		}
		rows[i] = row
	}
	return emitRows(rows, cols)
}

// outputValue unwraps FindAll's {"value": ..., "type": ...} output cells. A
// match condition often has an empty value; its verdict then stands in.
func outputValue(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	x, ok := m["value"]
	if !ok {
		return v
	}
	if s, _ := x.(string); s == "" && m["type"] == "match_condition" {
		if b, _ := m["is_matched"].(bool); b {
			return "yes"
		}
		return "no"
	}
	return x
}

func writeCandidates(w io.Writer, cands []map[string]any) {
	if len(cands) == 0 {
		fmt.Fprintln(w, "_No matches yet._")
		return
	}
	for i, c := range cands {
		status := ""
		if faAll {
			status = " [" + str(c, "match_status") + "]"
		}
		fmt.Fprintf(w, "### %d. %s%s\n%s\n", i+1, oneLine(str(c, "name")), status, str(c, "url"))
		if d := strings.TrimSpace(str(c, "description")); d != "" {
			fmt.Fprintf(w, "%s\n", oneLine(d))
		}
		if out, ok := c["output"].(map[string]any); ok && len(out) > 0 {
			keys := make([]string, 0, len(out))
			for k := range out {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(w, "- **%s:** %s\n", k, oneLine(render.Cell(outputValue(out[k]))))
			}
		}
		fmt.Fprintln(w)
	}
}

var findallCmd = &cobra.Command{
	Use:   "findall",
	Short: "FindAll (beta): build verified lists of companies, people or other entities",
}

var findallRunCmd = &cobra.Command{
	Use:   "run <objective>",
	Short: "Start a FindAll run (drafts the spec from the objective unless given)",
	Long:  "Start a FindAll run. Start with -g preview to validate criteria on 5-10 candidates before a full run.",
	Example: `  para findall run "AI companies in Poland that raised a Series A in 2026" --limit 20 --wait
  para findall run "Berlin devtools startups" --entity companies \
      --condition "devtools=Builds tools for software developers" \
      --condition "berlin=Headquartered in Berlin" --generator base --wait
  para findall ingest "Ukrainian SaaS founders in Warsaw" --json > spec.json   # edit, then:
  para findall run --spec @spec.json --wait`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body, err := buildFindAllBody(cmd, objective)
		if err != nil {
			return err
		}
		run, err := findallDo(cmd, http.MethodPost, "/v1beta/findall/runs", body)
		if err != nil {
			return err
		}
		id := str(run, "findall_id")
		if !faWait {
			if format() == "json" {
				return writeJSON(stdout, run)
			}
			fmt.Fprintln(stdout, id)
			fmt.Fprintf(stderr, "findall %s (%s); follow with: para findall result %s --wait\n", str(run, "status.status"), faGenerator, id)
			return nil
		}
		if _, err := waitFindAll(cmd, id); err != nil {
			return err
		}
		return printFindAllResult(cmd, id)
	},
}

var findallIngestCmd = &cobra.Command{
	Use:   "ingest <objective>",
	Short: "Draft a FindAll spec (entity type + match conditions) from an objective",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		v, err := ingest(cmd, objective)
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeJSON(stdout, v)
		}
		fmt.Fprintf(stdout, "**entity type:** %s\n\n", str(v, "entity_type"))
		for _, c := range objects(v["match_conditions"]) {
			fmt.Fprintf(stdout, "- `%s`: %s\n", str(c, "name"), str(c, "description"))
		}
		return nil
	},
}

var findallGetCmd = &cobra.Command{
	Use:   "get <findall-id>",
	Short: "Show a FindAll run's status and counts",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		v, err := findallDo(cmd, http.MethodGet, findallPath(args[0], ""), nil)
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeJSON(stdout, v)
		}
		fmt.Fprintln(stdout, findallLine(v))
		if r := str(v, "status.termination_reason"); r != "" {
			fmt.Fprintf(stdout, "**terminated:** %s\n", r)
		}
		return nil
	},
}

var findallResultCmd = &cobra.Command{
	Use:   "result <findall-id>",
	Short: "List a FindAll run's matches (snapshot; --wait for the final list)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if faWait {
			if _, err := waitFindAll(cmd, args[0]); err != nil {
				return err
			}
		}
		return printFindAllResult(cmd, args[0])
	},
}

var findallCancelCmd = &cobra.Command{
	Use:   "cancel <findall-id>",
	Short: "Cancel a FindAll run",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// The API answers 204 with no body.
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		if _, err := cli.Do(ctx, client.Request{Method: http.MethodPost, Path: findallPath(args[0], "cancel"), Headers: findallHdr()}); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s cancelled\n", args[0])
		return nil
	},
}

var findallExtendCmd = &cobra.Command{
	Use:   "extend <findall-id>",
	Short: "Raise a FindAll run's match limit to find more matches",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if faMore <= 0 {
			return fmt.Errorf("--more N is required")
		}
		// The answer is the run's updated spec, not the run.
		v, err := findallDo(cmd, http.MethodPost, findallPath(args[0], "extend"), map[string]any{"additional_match_limit": faMore})
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeJSON(stdout, v)
		}
		fmt.Fprintf(stdout, "%s extended: match limit now %s; read with: para findall result %s --wait\n", args[0], str(v, "match_limit"), args[0])
		return nil
	},
}

var findallEnrichCmd = &cobra.Command{
	Use:     "enrich <findall-id>",
	Short:   "Add enrichment columns (a JSON schema) researched for every match",
	Example: `  para findall enrich <id> --schema '{"type":"object","properties":{"ceo":{"type":"string"},"employees":{"type":"string"}}}'`,
	Args:    cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if faEnrich == "" {
			return fmt.Errorf("--schema is required")
		}
		raw, err := readJSONArg("schema", faEnrich)
		if err != nil {
			return err
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			return fmt.Errorf("--schema: %w", err)
		}
		outSchema := map[string]any{"type": "json", "json_schema": schema}
		if t, _ := schema["type"].(string); t == "json" {
			outSchema = schema
		}
		v, err := findallDo(cmd, http.MethodPost, findallPath(args[0], "enrich"), map[string]any{"processor": faEnrichProc, "output_schema": outSchema})
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeJSON(stdout, v)
		}
		fmt.Fprintf(stdout, "enrichment added to %s; read with: para findall result %s --wait\n", args[0], args[0])
		return nil
	},
}

var findallSchemaCmd = &cobra.Command{
	Use:   "schema <findall-id>",
	Short: "Show the spec a FindAll run uses (conditions, enrichments)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		v, err := findallDo(cmd, http.MethodGet, findallPath(args[0], "schema"), nil)
		if err != nil {
			return err
		}
		return writeJSON(stdout, v)
	},
}

var entitiesCmd = &cobra.Command{
	Use:   "entities <objective>",
	Short: "Fast entity search: matching people or companies in seconds",
	Example: `  para entities "fintech companies in Warsaw" --limit 20
  para entities "CTOs of Polish logistics startups" --type people --format csv`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		objective, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body := map[string]any{"entity_type": entType, "objective": objective}
		if entLimit > 0 {
			body["match_limit"] = entLimit
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Post(ctx, "/v1beta/findall/entity-search", body)
		if err != nil {
			return err
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		if format() == "json" && len(fieldsFlag) == 0 {
			return writeJSON(stdout, v)
		}
		ents := objects(v["entities"])
		if format() == "md" || format() == "table" {
			for _, e := range ents {
				e["description"] = truncate(str(e, "description"), 200)
			}
		}
		return emitRows(ents, []string{"name", "url", "description"})
	},
}

func init() {
	fl := findallRunCmd.Flags()
	fl.StringVar(&faEntityType, "entity", "", "entity type, e.g. companies, people, products (with --condition)")
	fl.StringArrayVar(&faConditions, "condition", nil, "match condition [name=]description (repeat)")
	fl.StringVar(&faSpec, "spec", "", "full spec JSON (from 'findall ingest --json'): inline, @file or -")
	fl.StringVarP(&faGenerator, "generator", "g", "core", "base, core, pro or preview")
	fl.IntVarP(&faLimit, "limit", "n", 10, "max matches to find")
	fl.StringArrayVar(&faExclude, "exclude", nil, "skip this entity: name or name=url (repeat)")
	fl.StringVar(&faMetadata, "metadata", "", "JSON object stored with the run")
	for _, c := range []*cobra.Command{findallRunCmd, findallResultCmd} {
		c.Flags().BoolVar(&faWait, "wait", false, "block until the run finishes")
		c.Flags().DurationVar(&waitMax, "wait-timeout", 2*time.Hour, "give up waiting after this long (0 = never)")
		c.Flags().DurationVar(&pollEvery, "poll", 10*time.Second, "status polling interval")
		c.Flags().BoolVar(&faAll, "all", false, "list every evaluated candidate, not only matches")
	}
	findallExtendCmd.Flags().IntVar(&faMore, "more", 0, "additional matches to find")
	findallEnrichCmd.Flags().StringVar(&faEnrich, "schema", "", "enrichment JSON schema: inline, @file or -")
	findallEnrichCmd.Flags().StringVarP(&faEnrichProc, "processor", "p", "core", "task processor for the enrichment")
	findallCmd.AddCommand(findallRunCmd, findallIngestCmd, findallGetCmd, findallResultCmd, findallCancelCmd, findallExtendCmd, findallEnrichCmd, findallSchemaCmd)

	entitiesCmd.Flags().StringVarP(&entType, "type", "t", "companies", "companies or people")
	entitiesCmd.Flags().IntVarP(&entLimit, "limit", "n", 0, "max entities, 5-1000 (API default 100)")

	rootCmd.AddCommand(findallCmd, entitiesCmd)
}
