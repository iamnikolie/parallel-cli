package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/iamnikolie/parallel-cli/internal/client"
	"github.com/spf13/cobra"
)

// ask wraps the OpenAI-compatible Responses API: one question in, a cited
// answer out, grounded in live web research within ~5-60 s.

var (
	askEffort       string
	askInstructions string
	askSchema       string
	askPrevious     string
	askStream       bool
	askSources      sourceFlags
	askData         dataSourceFlags
	askMCP          []string
	askMaxAge       int
)

func buildAskBody(question string) (map[string]any, error) {
	body := map[string]any{"model": "parallel", "input": question}
	if askEffort != "" {
		body["reasoning"] = map[string]any{"effort": askEffort}
	}
	if askInstructions != "" {
		body["instructions"] = askInstructions
	}
	if askPrevious != "" {
		body["previous_response_id"] = askPrevious
	}
	if askSchema != "" {
		raw, err := readJSONArg("schema", askSchema)
		if err != nil {
			return nil, err
		}
		body["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "answer", "schema": raw}}
	}
	if askSources.after != "" {
		return nil, fmt.Errorf("--after is not supported by ask; use 'para task run' for date filters")
	}
	var tools []any
	if len(askSources.include) > 0 || len(askSources.exclude) > 0 {
		f := map[string]any{}
		if len(askSources.include) > 0 {
			f["allowed_domains"] = askSources.include
		}
		if len(askSources.exclude) > 0 {
			f["blocked_domains"] = askSources.exclude
		}
		tools = append(tools, map[string]any{"type": "web_search", "filters": f})
	}
	for i, s := range askMCP {
		label, u, ok := strings.Cut(s, "=")
		if !ok || strings.Contains(label, "://") {
			label, u = fmt.Sprintf("mcp%d", i+1), s
		}
		tools = append(tools, map[string]any{"type": "mcp", "server_label": label, "server_url": u, "require_approval": "never"})
	}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	if ds := askData.build(); ds != nil {
		body["data_sources"] = ds
	}
	if askMaxAge > 0 {
		body["fetch_policy"] = map[string]any{"max_age_seconds": askMaxAge}
	}
	if askStream {
		body["stream"] = true
	}
	return body, nil
}

// answerParts collects the message text and its URL citations from a
// Response's output items.
func answerParts(v map[string]any) (string, []map[string]any) {
	var text strings.Builder
	var cites []map[string]any
	for _, item := range objects(v["output"]) {
		if str(item, "type") != "message" {
			continue
		}
		for _, part := range objects(item["content"]) {
			if str(part, "type") != "output_text" {
				continue
			}
			text.WriteString(str(part, "text"))
			cites = append(cites, objects(part["annotations"])...)
		}
	}
	return strings.TrimSpace(text.String()), cites
}

func countSearches(v map[string]any) int {
	n := 0
	for _, item := range objects(v["output"]) {
		if str(item, "type") == "web_search_call" {
			n++
		}
	}
	return n
}

func writeCitations(w io.Writer, cites []map[string]any) {
	seen := map[string]bool{}
	var lines []string
	for _, c := range cites {
		u := str(c, "url")
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		t := oneLine(str(c, "title"))
		if t == "" {
			t = u
		}
		lines = append(lines, fmt.Sprintf("%d. %s — %s", len(lines)+1, t, u))
	}
	if len(lines) == 0 {
		return
	}
	fmt.Fprintln(w, "\nSources:")
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
}

func printAnswer(v map[string]any) error {
	if format() == "json" {
		if len(fieldsFlag) > 0 {
			return writeJSON(stdout, project(v, fieldsFlag))
		}
		return writeJSON(stdout, v)
	}
	if msg := str(v, "error.message"); msg != "" {
		return fmt.Errorf("response %s: %s", str(v, "status"), msg)
	}
	text, cites := answerParts(v)
	if text == "" {
		fmt.Fprintln(stdout, "_No answer._")
	} else {
		fmt.Fprintln(stdout, text)
	}
	writeCitations(stdout, cites)
	answerFooter(v)
	return nil
}

func answerFooter(v map[string]any) {
	parts := []string{"response " + str(v, "id")}
	if n := countSearches(v); n > 0 {
		parts = append(parts, fmt.Sprintf("%d web calls", n))
	}
	e := str(v, "effort_used")
	if e == "" {
		e = str(v, "reasoning.effort")
	}
	if e != "" {
		parts = append(parts, "effort "+e)
	}
	fmt.Fprintf(stderr, "(%s)\n", strings.Join(parts, " · "))
}

var askCmd = &cobra.Command{
	Use:   "ask <question>",
	Short: "Grounded answer with citations from live web research (Responses API)",
	Example: `  para ask "Who is the current CEO of the largest cloud provider by revenue?" --effort low
  para ask "How have G7 corporate tax rates shifted since 2020?" --effort high --stream
  para ask "Latest stable Go version" --include-domain go.dev
  para ask "And the one before it?" --previous <response-id>`,
	Args: cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		q, err := readArg(strings.Join(args, " "))
		if err != nil {
			return err
		}
		body, err := buildAskBody(q)
		if err != nil {
			return err
		}
		ctx, cancel := reqCtx(cmd)
		defer cancel()
		if !askStream {
			raw, err := cli.Post(ctx, "/v1/responses", body)
			if err != nil {
				return err
			}
			v, err := decodeObject(raw)
			if err != nil {
				return err
			}
			return printAnswer(v)
		}
		return streamAnswer(cmd, body)
	},
}

// streamAnswer prints text deltas as they arrive; the final response.completed
// event supplies citations (md) or is the whole output (json).
func streamAnswer(cmd *cobra.Command, body map[string]any) error {
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	var final map[string]any
	wrote := false
	err := cli.Stream(ctx, client.Request{Method: http.MethodPost, Path: "/v1/responses", Body: body}, func(data []byte) error {
		var ev map[string]any
		if json.Unmarshal(data, &ev) != nil {
			return nil
		}
		switch str(ev, "type") {
		case "response.output_text.delta":
			if format() != "json" {
				fmt.Fprint(stdout, str(ev, "delta"))
				wrote = true
			}
		case "response.web_search_call.searching":
			if format() != "json" {
				fmt.Fprint(stderr, "· searching\n")
			}
		case "response.completed", "response.failed", "response.incomplete":
			final, _ = ev["response"].(map[string]any)
		case "error":
			return fmt.Errorf("stream error: %s", str(ev, "message"))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if format() == "json" {
		if final == nil {
			return fmt.Errorf("stream ended without a final response")
		}
		return writeJSON(stdout, final)
	}
	if wrote {
		fmt.Fprintln(stdout)
	}
	if final != nil {
		if msg := str(final, "error.message"); msg != "" {
			return fmt.Errorf("response %s: %s", str(final, "status"), msg)
		}
		_, cites := answerParts(final)
		writeCitations(stdout, cites)
		answerFooter(final)
	}
	return nil
}

func init() {
	fl := askCmd.Flags()
	fl.StringVarP(&askEffort, "effort", "e", "", "low (~5-10s), medium (default, ~15-20s), high (~30-60s), or auto (picks low or medium)")
	fl.StringVar(&askInstructions, "instructions", "", "system instructions for the answer")
	fl.StringVar(&askSchema, "schema", "", "JSON schema for a structured answer: inline, @file or -")
	fl.StringVar(&askPrevious, "previous", "", "continue from an earlier response id")
	fl.BoolVar(&askStream, "stream", false, "print the answer as it is written")
	fl.StringArrayVar(&askMCP, "mcp", nil, "MCP server the model may call: [label=]url (repeat)")
	fl.IntVar(&askMaxAge, "max-age", 0, "fetch pages live when the cached copy is older than this many seconds (min 600; slower)")
	askData.register(askCmd)
	askSources.register(askCmd)
	rootCmd.AddCommand(askCmd)
}
