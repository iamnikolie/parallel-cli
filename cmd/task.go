package cmd

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/iamnikolie/parallel-cli/internal/client"
	"github.com/spf13/cobra"
)

// Task runs are asynchronous: run returns an id, result blocks server-side
// until the run finishes (bounded by ?timeout, 408 when it is not done yet).

const (
	betaEvents  = "events-sse-2025-07-24"
	betaMCP     = "mcp-server-2025-07-17"
	betaWebhook = "webhook-2025-08-12"
)

var (
	taskProcessor string
	taskSchema    string
	taskOutput    string
	taskInputJSON string
	taskMetadata  string
	taskPrevious  string
	taskMCP       []string
	taskWebhook   string
	taskSources   sourceFlags
	taskCountry   string
	taskData      dataSourceFlags
	taskMaxAge    int
	taskWait      bool
	batchWait     bool
	taskProgress  bool
	taskInputs    string
	waitMax       time.Duration
	pollEvery     time.Duration
)

// taskSpec turns --schema/--output into a task_spec. --schema takes a bare
// JSON schema or a full {"type":"json","json_schema":...}; --output is a text
// description of the answer.
func taskSpec() (map[string]any, error) {
	if taskSchema != "" && taskOutput != "" {
		return nil, fmt.Errorf("--schema and --output are mutually exclusive")
	}
	switch {
	case taskSchema != "":
		raw, err := readJSONArg("schema", taskSchema)
		if err != nil {
			return nil, err
		}
		schema, err := outputSchema(raw)
		if err != nil {
			return nil, err
		}
		return map[string]any{"output_schema": schema}, nil
	case taskOutput != "":
		return map[string]any{"output_schema": map[string]any{"type": "text", "description": taskOutput}}, nil
	}
	return nil, nil
}

// outputSchema wraps a bare JSON schema as {"type":"json","json_schema":...};
// an already-wrapped json/text/auto schema passes through.
func outputSchema(raw json.RawMessage) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("--schema: want a JSON object: %w", err)
	}
	if t, _ := m["type"].(string); t == "json" || t == "text" || t == "auto" {
		return m, nil
	}
	requireAll(m)
	return map[string]any{"type": "json", "json_schema": m}, nil
}

// requireAll marks every top-level property required when the schema names
// none: the API demands it and otherwise rewrites the schema with a warning.
func requireAll(schema map[string]any) {
	props, ok := schema["properties"].(map[string]any)
	if !ok || schema["required"] != nil {
		return
	}
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	sort.Strings(req)
	schema["required"] = req
	if _, set := schema["additionalProperties"]; !set {
		schema["additionalProperties"] = false
	}
}

// taskInput returns the run input: --input-json as an object, else the text.
func taskInput(text string) (any, error) {
	if taskInputJSON != "" {
		if text != "" {
			return nil, fmt.Errorf("give the input as text or --input-json, not both")
		}
		raw, err := readJSONArg("input-json", taskInputJSON)
		if err != nil {
			return nil, err
		}
		return raw, nil
	}
	if text == "" {
		return nil, fmt.Errorf("task input is empty")
	}
	return text, nil
}

func buildTaskBody(text string) (map[string]any, []string, error) {
	in, err := taskInput(text)
	if err != nil {
		return nil, nil, err
	}
	body := map[string]any{"processor": taskProcessor, "input": in}
	var betas []string
	spec, err := taskSpec()
	if err != nil {
		return nil, nil, err
	}
	if spec != nil {
		body["task_spec"] = spec
	}
	sp, err := taskSources.policy()
	if err != nil {
		return nil, nil, err
	}
	if sp != nil {
		body["source_policy"] = sp
	}
	adv := map[string]any{}
	if taskCountry != "" {
		adv["location"] = strings.ToUpper(taskCountry)
	}
	if ds := taskData.build(); ds != nil {
		adv["data_sources"] = ds
	}
	if taskMaxAge > 0 {
		adv["fetch_policy"] = map[string]any{"max_age_seconds": taskMaxAge}
	}
	if len(adv) > 0 {
		body["advanced_settings"] = adv
	}
	if taskMetadata != "" {
		md, err := readJSONArg("metadata", taskMetadata)
		if err != nil {
			return nil, nil, err
		}
		body["metadata"] = md
	}
	if taskPrevious != "" {
		body["previous_interaction_id"] = taskPrevious
	}
	if len(taskMCP) > 0 {
		servers := make([]map[string]any, len(taskMCP))
		for i, s := range taskMCP {
			name, u, ok := strings.Cut(s, "=")
			if !ok {
				name, u = fmt.Sprintf("mcp%d", i+1), s
			}
			servers[i] = map[string]any{"type": "url", "name": name, "url": u}
		}
		body["mcp_servers"] = servers
		betas = append(betas, betaMCP)
	}
	if taskWebhook != "" {
		body["webhook"] = map[string]any{"url": taskWebhook, "event_types": []string{"task_run.status"}}
		betas = append(betas, betaWebhook)
	}
	if taskProgress {
		body["enable_events"] = true
		betas = append(betas, betaEvents)
	}
	return body, betas, nil
}

func betaHeader(betas []string) map[string]string {
	if len(betas) == 0 {
		return nil
	}
	return map[string]string{"parallel-beta": strings.Join(betas, ",")}
}

func getRun(cmd *cobra.Command, id string) (map[string]any, error) {
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	raw, err := cli.Do(ctx, client.Request{Method: http.MethodGet, Path: "/v1/tasks/runs/" + url.PathEscape(id)})
	if err != nil {
		return nil, err
	}
	return decodeObject(raw)
}

// waitResult blocks on the result endpoint in slices of at most a minute so
// progress shows on stderr and --wait-timeout is honoured.
func waitResult(cmd *cobra.Command, id string) (map[string]any, error) {
	deadline := time.Now().Add(waitMax)
	last := ""
	for {
		slice := 60
		if waitMax > 0 {
			left := int(time.Until(deadline).Seconds())
			if left <= 0 {
				return nil, fmt.Errorf("task run %s still %s after %s; resume with: para task result %s", id, last, waitMax, id)
			}
			if left < slice {
				slice = left
			}
		}
		ctx, cancel := reqCtx(cmd)
		raw, err := cli.Do(ctx, client.Request{
			Method: http.MethodGet,
			Path:   "/v1/tasks/runs/" + url.PathEscape(id) + "/result",
			Query:  url.Values{"timeout": {strconv.Itoa(slice)}},
		})
		cancel()
		if err == nil {
			return decodeObject(raw)
		}
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusRequestTimeout {
			return nil, err
		}
		run, err := getRun(cmd, id)
		if err != nil {
			return nil, err
		}
		if s := str(run, "status"); s != last {
			fmt.Fprintf(stderr, "task run %s: %s\n", id, s)
			last = s
		}
		if s := str(run, "status"); s == "failed" || s == "cancelled" {
			return map[string]any{"run": run}, nil
		}
	}
}

// streamProgress prints a run's progress events on stderr until it ends.
func streamProgress(cmd *cobra.Command, path string) error {
	return cli.Stream(cmd.Context(), client.Request{Method: http.MethodGet, Path: path}, func(data []byte) error {
		v, err := decode(data)
		if err != nil {
			return nil
		}
		switch t := str(v, "type"); {
		case strings.HasPrefix(t, "task_run.progress_msg"):
			fmt.Fprintf(stderr, "· %s\n", oneLine(str(v, "message")))
		case t == "task_run.progress_stats":
			fmt.Fprintf(stderr, "· %s%% (sources: %s considered, %s read)\n", str(v, "progress_meter"), orZero(str(v, "source_stats.num_sources_considered")), orZero(str(v, "source_stats.num_sources_read")))
		case t == "task_run.state":
			fmt.Fprintf(stderr, "task run: %s\n", str(v, "run.status"))
		case t == "error":
			fmt.Fprintf(stderr, "! %s\n", str(v, "error.message"))
		}
		return nil
	})
}

func printTaskResult(v map[string]any) error {
	if format() == "json" {
		if len(fieldsFlag) > 0 {
			return writeJSON(stdout, project(v, fieldsFlag))
		}
		return writeJSON(stdout, v)
	}
	run, _ := v["run"].(map[string]any)
	if run == nil {
		run = v
	}
	writeTaskRun(stdout, run)
	if out, ok := v["output"].(map[string]any); ok {
		writeTaskOutput(stdout, out)
	}
	warnings(run)
	if s := str(run, "status"); s == "failed" {
		return fmt.Errorf("task run failed")
	}
	return nil
}

func writeTaskRun(w io.Writer, run map[string]any) {
	fmt.Fprintf(w, "**task run:** %s · %s · %s\n", str(run, "run_id"), str(run, "processor"), str(run, "status"))
	if msg := str(run, "error.message"); msg != "" {
		fmt.Fprintf(w, "**error:** %s\n", msg)
	}
}

func writeTaskOutput(w io.Writer, out map[string]any) {
	content := out["content"]
	// An auto-schema answer to a plain question comes back as {"output": "..."}.
	if m, ok := content.(map[string]any); ok && len(m) == 1 {
		if t, ok := m["output"].(string); ok {
			content = t
		}
	}
	switch c := content.(type) {
	case string:
		fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(c))
	case nil:
	default:
		fmt.Fprintln(w, "\n```json")
		fmt.Fprintln(w, prettyJSON(c))
		fmt.Fprintln(w, "```")
	}
	writeBasis(w, objects(out["basis"]))
}

// writeBasis lists each field's citations, compactly: the reasoning stays in
// --json, since it is long and mostly restates the answer.
func writeBasis(w io.Writer, basis []map[string]any) {
	if len(basis) == 0 {
		return
	}
	fmt.Fprintln(w, "\nSources:")
	for _, b := range basis {
		var urls []string
		for _, c := range objects(b["citations"]) {
			urls = append(urls, str(c, "url"))
		}
		if len(urls) == 0 && format() != "md" {
			continue
		}
		conf := str(b, "confidence")
		if conf == "" && format() == "md" {
			conf = "confidence unavailable"
		}
		if conf != "" {
			conf = " [" + conf + "]"
		}
		fmt.Fprintf(w, "- %s%s: %s\n", str(b, "field"), conf, strings.Join(urls, ", "))
	}
}

var taskCmd = &cobra.Command{
	Use:   "task",
	Short: "Task API: deep research and enrichment runs with structured, cited output",
}

var taskRunCmd = &cobra.Command{
	Use:   "run [input]",
	Short: "Start a task run (prints the run id; --wait blocks for the result)",
	Example: `  para task run "What was France's GDP in 2023?" --processor base --wait
  para task run "Stripe" --schema '{"type":"object","properties":{"ceo":{"type":"string"},"hq":{"type":"string"}}}' --wait
  para task run --input-json '{"company":"Parallel Web Systems"}' --output "Founding year and founders" --processor core --wait
  para task run - --processor ultra --progress --wait < brief.txt`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		text, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body, betas, err := buildTaskBody(text)
		if err != nil {
			return err
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Do(ctx, client.Request{Method: http.MethodPost, Path: "/v1/tasks/runs", Body: body, Headers: betaHeader(betas)})
		if err != nil {
			return err
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		id := str(v, "run_id")
		if !taskWait {
			if format() == "json" {
				return writeJSON(stdout, v)
			}
			fmt.Fprintln(stdout, id)
			fmt.Fprintf(stderr, "task run %s (%s); follow with: para task result %s\n", str(v, "status"), taskProcessor, id)
			return nil
		}
		fmt.Fprintf(stderr, "task run %s: %s\n", id, str(v, "status"))
		if taskProgress {
			if err := streamProgress(cmd, "/v1/tasks/runs/"+url.PathEscape(id)+"/events"); err != nil {
				fmt.Fprintf(stderr, "! progress stream ended: %v\n", err)
			}
		}
		res, err := waitResult(cmd, id)
		if err != nil {
			return err
		}
		return printTaskResult(res)
	},
}

var taskGetCmd = &cobra.Command{
	Use:   "get <run-id>",
	Short: "Show a task run's status (no output; see 'task result')",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		v, err := getRun(cmd, args[0])
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeJSON(stdout, v)
		}
		writeTaskRun(stdout, v)
		return nil
	},
}

var taskResultCmd = &cobra.Command{
	Use:   "result <run-id>",
	Short: "Wait for a task run and print its output",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		v, err := waitResult(cmd, args[0])
		if err != nil {
			return err
		}
		return printTaskResult(v)
	},
}

var taskEventsCmd = &cobra.Command{
	Use:   "events <run-id>",
	Short: "Stream a task run's progress events (run must be created with --progress)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		path := "/v1/tasks/runs/" + url.PathEscape(args[0]) + "/events"
		if format() == "json" {
			return cli.Stream(cmd.Context(), client.Request{Method: http.MethodGet, Path: path}, func(d []byte) error {
				_, err := fmt.Fprintf(stdout, "%s\n", d)
				return err
			})
		}
		return streamProgress(cmd, path)
	},
}

var taskInputCmd = &cobra.Command{
	Use:   "input <run-id>",
	Short: "Show the input a task run was created with",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Do(ctx, client.Request{Method: http.MethodGet, Path: "/v1/tasks/runs/" + url.PathEscape(args[0]) + "/input"})
		if err != nil {
			return err
		}
		return writeRaw(raw)
	},
}

// readInputs parses --inputs: a JSON array, or JSONL / plain lines (one input
// per line; a line that is not JSON is taken as text).
func readInputs(s string) ([]any, error) {
	var b []byte
	var err error
	switch {
	case s == "-":
		b, err = io.ReadAll(stdin)
	case strings.HasPrefix(s, "@"):
		b, err = os.ReadFile(s[1:])
	default:
		b = []byte(s)
	}
	if err != nil {
		return nil, fmt.Errorf("--inputs: %w", err)
	}
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var arr []any
		if err := json.Unmarshal(b, &arr); err != nil {
			return nil, fmt.Errorf("--inputs: %w", err)
		}
		return arr, nil
	}
	var out []any
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(line), &v) == nil {
			if _, isObj := v.(map[string]any); isObj {
				out = append(out, v)
				continue
			}
		}
		out = append(out, line)
	}
	return out, sc.Err()
}

var taskBatchCmd = &cobra.Command{
	Use:   "batch",
	Short: "Run one task spec over many inputs as a task group; prints a row per input",
	Example: `  printf 'Stripe\nAdyen\nMollie\n' | para task batch --inputs - --schema @company.json --processor base
  para task batch --inputs @companies.jsonl --output "CEO name" --format csv > ceos.csv
  para task batch --inputs @rows.json --schema @s.json --wait=false   # prints the taskgroup id`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskInputs == "" {
			return fmt.Errorf("--inputs is required (JSON array, JSONL or lines; inline, @file or -)")
		}
		inputs, err := readInputs(taskInputs)
		if err != nil {
			return err
		}
		if len(inputs) == 0 {
			return fmt.Errorf("--inputs has no rows")
		}
		spec, err := taskSpec()
		if err != nil {
			return err
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Post(ctx, "/v1/tasks/groups", map[string]any{})
		if err != nil {
			return err
		}
		g, err := decodeObject(raw)
		if err != nil {
			return err
		}
		gid := str(g, "taskgroup_id")
		base := "/v1/tasks/groups/" + url.PathEscape(gid)
		for start := 0; start < len(inputs); start += 1000 {
			end := min(start+1000, len(inputs))
			runs := make([]map[string]any, 0, end-start)
			for _, in := range inputs[start:end] {
				runs = append(runs, map[string]any{"input": in, "processor": taskProcessor})
			}
			body := map[string]any{"inputs": runs}
			if spec != nil {
				body["default_task_spec"] = spec
			}
			if _, err := cli.Do(ctx, client.Request{Method: http.MethodPost, Path: base + "/runs", Body: body}); err != nil {
				return fmt.Errorf("add runs to %s: %w", gid, err)
			}
		}
		fmt.Fprintf(stderr, "task group %s: %d runs (%s)\n", gid, len(inputs), taskProcessor)
		if !batchWait {
			fmt.Fprintln(stdout, gid)
			fmt.Fprintf(stderr, "follow with: para task group %s --wait\n", gid)
			return nil
		}
		return finishGroup(cmd, gid)
	},
}

var taskGroupCmd = &cobra.Command{
	Use:   "group <taskgroup-id>",
	Short: "Show a task group's status; --wait prints every run's output when done",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if taskWait {
			return finishGroup(cmd, args[0])
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		raw, err := cli.Do(ctx, client.Request{Method: http.MethodGet, Path: "/v1/tasks/groups/" + url.PathEscape(args[0])})
		if err != nil {
			return err
		}
		if format() == "json" {
			return writeRaw(raw)
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		fmt.Fprintln(stdout, groupLine(v))
		return nil
	},
}

func groupLine(v map[string]any) string {
	return fmt.Sprintf("**task group:** %s · %s runs · %s · active=%s",
		str(v, "taskgroup_id"), str(v, "status.num_task_runs"), str(v, "status.task_run_status_counts"), str(v, "status.is_active"))
}

// finishGroup polls the group until no run is active, then streams the runs
// with inputs and outputs and prints one row each.
func finishGroup(cmd *cobra.Command, gid string) error {
	base := "/v1/tasks/groups/" + url.PathEscape(gid)
	start := time.Now()
	deadline := start.Add(waitMax)
	last := ""
	for {
		ctx, cancel := reqCtx(cmd)
		raw, err := cli.Do(ctx, client.Request{Method: http.MethodGet, Path: base})
		cancel()
		if err != nil {
			return err
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		if counts := str(v, "status.task_run_status_counts"); counts != last {
			fmt.Fprintf(stderr, "task group %s: %s\n", gid, counts)
			last = counts
		}
		if str(v, "status.is_active") == "false" {
			break
		}
		if waitMax > 0 && time.Now().After(deadline) {
			return fmt.Errorf("task group %s still active after %s; resume with: para task group %s --wait", gid, waitMax, gid)
		}
		select {
		case <-cmd.Context().Done():
			return cmd.Context().Err()
		case <-time.After(pollDelay(time.Since(start), pollEvery)):
		}
	}
	var rows []map[string]any
	err := cli.Stream(cmd.Context(), client.Request{
		Method: http.MethodGet,
		Path:   base + "/runs",
		Query:  url.Values{"include_input": {"true"}, "include_output": {"true"}},
	}, func(data []byte) error {
		v, err := decode(data)
		if err != nil {
			return nil
		}
		if str(v, "type") == "error" {
			fmt.Fprintf(stderr, "! %s\n", str(v, "error.message"))
			return nil
		}
		if m, ok := v.(map[string]any); ok && str(m, "type") == "task_run.state" {
			rows = append(rows, m)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return emitGroupRows(rows)
}

// emitGroupRows flattens each run to input + output fields. JSON output keeps
// the full events; md/table/csv put a JSON output's top-level keys in columns.
func emitGroupRows(events []map[string]any) error {
	if format() == "json" && len(fieldsFlag) == 0 {
		return writeJSON(stdout, events)
	}
	rows := make([]map[string]any, 0, len(events))
	colSet := map[string]bool{}
	var cols []string
	add := func(c string) {
		if !colSet[c] {
			colSet[c] = true
			cols = append(cols, c)
		}
	}
	add("input")
	for _, e := range events {
		row := map[string]any{"run_id": str(e, "run.run_id"), "status": str(e, "run.status")}
		in, _ := getPath(e, "input.input")
		row["input"] = in
		content, _ := getPath(e, "output.content")
		switch c := content.(type) {
		case map[string]any:
			for k, val := range c {
				row[k] = val
				add(k)
			}
		case nil:
		default:
			row["output"] = c
			add("output")
		}
		rows = append(rows, row)
	}
	add("status")
	add("run_id")
	return emitRows(rows, cols)
}

func init() {
	addSpecFlags := func(c *cobra.Command) {
		fl := c.Flags()
		fl.StringVarP(&taskProcessor, "processor", "p", "base", "lite, base, core, core2x, pro, ultra, ultra2x, ultra4x, ultra8x (append -fast for 3-5x lower latency on less fresh data)")
		fl.StringVar(&taskSchema, "schema", "", "output JSON schema (bare or {\"type\":\"json\",\"json_schema\":...}): inline, @file or -")
		fl.StringVar(&taskOutput, "output", "", "text description of the desired output (instead of --schema)")
	}
	addWait := func(c *cobra.Command, v *bool, def bool) {
		c.Flags().BoolVar(v, "wait", def, "block until done and print the output")
		c.Flags().DurationVar(&waitMax, "wait-timeout", 2*time.Hour, "give up waiting after this long (0 = never); the run keeps going")
	}

	addSpecFlags(taskRunCmd)
	fl := taskRunCmd.Flags()
	fl.StringVar(&taskInputJSON, "input-json", "", "structured input object: inline, @file or -")
	fl.StringVar(&taskMetadata, "metadata", "", "JSON object stored with the run")
	fl.StringVar(&taskPrevious, "previous", "", "interaction id of an earlier run to continue from")
	fl.StringArrayVar(&taskMCP, "mcp", nil, "MCP server the run may call: [name=]url (repeat)")
	fl.StringVar(&taskWebhook, "webhook", "", "URL to POST to when the run finishes")
	fl.BoolVar(&taskProgress, "progress", false, "enable progress events (shown on stderr with --wait)")
	fl.StringVar(&taskCountry, "country", "", "two-letter country code for geo-targeted research")
	fl.IntVar(&taskMaxAge, "max-age", 0, "fetch pages live when the cached copy is older than this many seconds (min 600)")
	taskData.register(taskRunCmd)
	taskSources.register(taskRunCmd)
	addWait(taskRunCmd, &taskWait, false)

	taskResultCmd.Flags().DurationVar(&waitMax, "wait-timeout", 2*time.Hour, "give up waiting after this long (0 = never)")

	addSpecFlags(taskBatchCmd)
	taskBatchCmd.Flags().StringVar(&taskInputs, "inputs", "", "inputs: JSON array, JSONL or one text per line; inline, @file or -")
	addWait(taskBatchCmd, &batchWait, true)
	pollFlag(taskBatchCmd)
	addWait(taskGroupCmd, &taskWait, false)
	pollFlag(taskGroupCmd)

	taskCmd.AddCommand(taskRunCmd, taskGetCmd, taskResultCmd, taskEventsCmd, taskInputCmd, taskBatchCmd, taskGroupCmd)
	rootCmd.AddCommand(taskCmd)
}
