package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/iamnikolie/parallel-cli/internal/client"
	"github.com/spf13/cobra"
)

// Monitors re-run a query on a schedule and record what changed: event_stream
// monitors watch a search query, snapshot monitors re-check a task run.

var (
	monFrequency string
	monProcessor string
	monSnapshot  string
	monSchema    string
	monBackfill  bool
	monWebhook   string
	monMetadata  string
	monLimit     int
	monCursor    string
	monType      string
	monStatus    string
	monGroup     string
	monAllEvents bool

	updFrequency string
	updProcessor string
	updWebhook   string
	updQuery     string
)

func monitorPath(id, tail string) string {
	p := "/v1/monitors/" + url.PathEscape(id)
	if tail != "" {
		p += "/" + tail
	}
	return p
}

func monitorDo(cmd *cobra.Command, method, path string, q url.Values, body any) ([]byte, error) {
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	return cli.Do(ctx, client.Request{Method: method, Path: path, Query: q, Body: body})
}

var monitorCols = []string{"monitor_id", "type", "status", "frequency", "processor", "settings.query", "last_run_at"}

func printMonitor(raw []byte) error {
	if format() == "json" {
		return writeRaw(raw)
	}
	v, err := decodeObject(raw)
	if err != nil {
		return err
	}
	if err := emitRows([]map[string]any{flatMonitor(v)}, monitorCols); err != nil {
		return err
	}
	// Snapshot monitors carry the latest output (on create; get may omit it).
	if snap, ok := getPath(v, "output.latest_snapshot"); ok && snap != nil && format() == "md" {
		fmt.Fprintln(stdout, "\n```json")
		fmt.Fprintln(stdout, prettyJSON(snap))
		fmt.Fprintln(stdout, "```")
	}
	return nil
}

func flatMonitor(m map[string]any) map[string]any {
	row := map[string]any{}
	for _, c := range monitorCols {
		if x, ok := getPath(m, c); ok {
			row[c] = x
		}
	}
	if q, ok := row["settings.query"].(string); ok {
		row["settings.query"] = truncate(q, 80)
	}
	return row
}

func webhookBody(u string) map[string]any {
	return map[string]any{"url": u, "event_types": []string{"monitor.event.detected", "monitor.execution.completed", "monitor.execution.failed"}}
}

var monitorCmd = &cobra.Command{
	Use:   "monitor",
	Short: "Monitors: re-run a web query on a schedule and report new events",
}

var monitorCreateCmd = &cobra.Command{
	Use:   "create [query]",
	Short: "Create a monitor for a query (or --snapshot of a task run)",
	Example: `  para monitor create "New funding rounds for Polish AI startups" --frequency 1d
  para monitor create "Price changes on example.com/pricing" --frequency 6h --schema @event.json --backfill
  para monitor create --snapshot <task-run-id> --frequency 1w --processor base`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		query, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body := map[string]any{"frequency": monFrequency, "processor": monProcessor}
		switch {
		case monSnapshot != "":
			if query != "" {
				return fmt.Errorf("--snapshot monitors take no query")
			}
			body["type"] = "snapshot"
			body["settings"] = map[string]any{"task_run_id": monSnapshot}
		case query != "":
			s := map[string]any{"query": query}
			if monSchema != "" {
				raw, err := readJSONArg("schema", monSchema)
				if err != nil {
					return err
				}
				schema, err := outputSchema(raw)
				if err != nil {
					return err
				}
				s["output_schema"] = schema
			}
			if monBackfill {
				s["include_backfill"] = true
			}
			body["type"] = "event_stream"
			body["settings"] = s
		default:
			return fmt.Errorf("give a query or --snapshot <task-run-id>")
		}
		if monWebhook != "" {
			body["webhook"] = webhookBody(monWebhook)
		}
		if monMetadata != "" {
			md, err := readJSONArg("metadata", monMetadata)
			if err != nil {
				return err
			}
			body["metadata"] = md
		}
		raw, err := monitorDo(cmd, http.MethodPost, "/v1/monitors", nil, body)
		if err != nil {
			return err
		}
		return printMonitor(raw)
	},
}

var monitorListCmd = &cobra.Command{
	Use:   "list",
	Short: "List monitors",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		q := url.Values{}
		if monLimit > 0 {
			q.Set("limit", strconv.Itoa(monLimit))
		}
		if monCursor != "" {
			q.Set("cursor", monCursor)
		}
		if monType != "" {
			q.Set("type", monType)
		}
		if monStatus != "" {
			q.Set("status", monStatus)
		}
		raw, err := monitorDo(cmd, http.MethodGet, "/v1/monitors", q, nil)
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
		ms := objects(v["monitors"])
		rows := make([]map[string]any, len(ms))
		for i, m := range ms {
			rows[i] = flatMonitor(m)
		}
		if err := emitRows(rows, monitorCols); err != nil {
			return err
		}
		if next := str(v, "next_cursor"); next != "" {
			fmt.Fprintf(stderr, "(more: --cursor %s)\n", next)
		}
		return nil
	},
}

var monitorGetCmd = &cobra.Command{
	Use:   "get <monitor-id>",
	Short: "Show a monitor (snapshot monitors include the latest snapshot)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := monitorDo(cmd, http.MethodGet, monitorPath(args[0], ""), nil, nil)
		if err != nil {
			return err
		}
		return printMonitor(raw)
	},
}

var monitorEventsCmd = &cobra.Command{
	Use:   "events <monitor-id>",
	Short: "List events a monitor detected, newest first",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		q := url.Values{}
		if monLimit > 0 {
			q.Set("limit", strconv.Itoa(monLimit))
		}
		if monCursor != "" {
			q.Set("cursor", monCursor)
		}
		if monGroup != "" {
			q.Set("event_group_id", monGroup)
		}
		if monAllEvents {
			q.Set("include_completions", "true")
		}
		raw, err := monitorDo(cmd, http.MethodGet, monitorPath(args[0], "events"), q, nil)
		if err != nil {
			return err
		}
		v, err := decodeObject(raw)
		if err != nil {
			return err
		}
		warnings(v)
		if format() == "json" && len(fieldsFlag) == 0 {
			return writeJSON(stdout, v)
		}
		evs := objects(v["events"])
		rows := make([]map[string]any, len(evs))
		for i, e := range evs {
			out := e["output"]
			if out == nil {
				out = e["changed_output"]
			}
			if out == nil {
				out = e["error_message"]
			}
			if _, isStr := out.(string); !isStr && out != nil {
				b, _ := json.Marshal(out)
				out = string(b)
			}
			date := str(e, "event_date")
			if date == "" {
				date = str(e, "timestamp")
			}
			rows[i] = map[string]any{"date": date, "type": str(e, "event_type"), "output": out, "event_group_id": str(e, "event_group_id")}
		}
		if err := emitRows(rows, []string{"date", "type", "output", "event_group_id"}); err != nil {
			return err
		}
		if next := str(v, "next_cursor"); next != "" {
			fmt.Fprintf(stderr, "(more: --cursor %s)\n", next)
		}
		return nil
	},
}

var monitorUpdateCmd = &cobra.Command{
	Use:   "update <monitor-id>",
	Short: "Change a monitor's frequency, processor, webhook or query",
	Example: `  para monitor update <id> --frequency 12h
  para monitor update <id> --query "Series A and B rounds for Polish AI startups"`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		body := map[string]any{}
		if updFrequency != "" {
			body["frequency"] = updFrequency
		}
		if updProcessor != "" {
			body["processor"] = updProcessor
		}
		if updWebhook != "" {
			body["webhook"] = webhookBody(updWebhook)
		}
		if updQuery != "" {
			body["settings"] = map[string]any{"query": updQuery}
		}
		if len(body) == 0 {
			return fmt.Errorf("nothing to update: pass --frequency, --processor, --webhook or --query")
		}
		raw, err := monitorDo(cmd, http.MethodPost, monitorPath(args[0], "update"), nil, body)
		if err != nil {
			return err
		}
		return printMonitor(raw)
	},
}

// monitorActionCmd builds the one-shot POST actions (cancel, trigger).
func monitorActionCmd(use, short, tail, done string) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <monitor-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := monitorDo(cmd, http.MethodPost, monitorPath(args[0], tail), nil, nil)
			if err != nil {
				return err
			}
			if format() == "json" && len(strings.TrimSpace(string(raw))) > 0 {
				return writeRaw(raw)
			}
			fmt.Fprintf(stdout, "%s %s\n", args[0], done)
			return nil
		},
	}
}

var monitorStatsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Count active monitors by processor",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		raw, err := monitorDo(cmd, http.MethodGet, "/v1/monitors/stats", nil, nil)
		if err != nil {
			return err
		}
		return writeRaw(raw)
	},
}

func init() {
	cf := monitorCreateCmd.Flags()
	cf.StringVar(&monFrequency, "frequency", "1d", "how often to run: <n>h, <n>d or <n>w, between 1h and 30d")
	cf.StringVarP(&monProcessor, "processor", "p", "lite", "lite, base or core")
	cf.StringVar(&monSnapshot, "snapshot", "", "re-check this task run's output instead of watching a query")
	cf.StringVar(&monSchema, "schema", "", "JSON schema for each event's output: inline, @file or -")
	cf.BoolVar(&monBackfill, "backfill", false, "first run returns a sample of recent matching events")
	cf.StringVar(&monWebhook, "webhook", "", "URL to POST events to")
	cf.StringVar(&monMetadata, "metadata", "", "JSON object stored with the monitor")

	uf := monitorUpdateCmd.Flags()
	uf.StringVar(&updFrequency, "frequency", "", "new frequency")
	uf.StringVarP(&updProcessor, "processor", "p", "", "new processor")
	uf.StringVar(&updWebhook, "webhook", "", "new webhook URL")
	uf.StringVar(&updQuery, "query", "", "new query (event_stream monitors)")

	lf := monitorListCmd.Flags()
	lf.IntVar(&monLimit, "limit", 20, "page size")
	lf.StringVar(&monCursor, "cursor", "", "cursor from a previous page")
	lf.StringVar(&monType, "type", "", "event_stream or snapshot")
	lf.StringVar(&monStatus, "status", "", "active or cancelled")

	ef := monitorEventsCmd.Flags()
	ef.IntVar(&monLimit, "limit", 20, "page size")
	ef.StringVar(&monCursor, "cursor", "", "cursor from a previous page")
	ef.StringVar(&monGroup, "group", "", "only events of this event_group_id")
	ef.BoolVar(&monAllEvents, "completions", false, "include execution completion/error events")

	monitorCmd.AddCommand(monitorCreateCmd, monitorListCmd, monitorGetCmd, monitorEventsCmd, monitorUpdateCmd,
		monitorActionCmd("cancel", "Stop a monitor", "cancel", "cancelled"),
		monitorActionCmd("trigger", "Run a monitor now, outside its schedule", "trigger", "triggered"),
		monitorStatsCmd)
	rootCmd.AddCommand(monitorCmd)
}
