package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// resetFlags restores every flag to its default: cobra keeps parsed values in
// package variables between Execute calls.
func resetFlags(c *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			sv.Replace(nil)
		} else {
			f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	c.Flags().VisitAll(reset)
	c.PersistentFlags().VisitAll(reset)
	for _, sub := range c.Commands() {
		resetFlags(sub)
	}
}

type call struct {
	method, path, query string
	headers             http.Header
	body                map[string]any
}

// run executes the CLI against a fake Parallel server answering with reply.
func run(t *testing.T, reply string, args ...string) (string, string, []call, error) {
	t.Helper()
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c := call{method: r.Method, path: r.URL.Path, query: r.URL.RawQuery, headers: r.Header}
		if len(b) > 0 {
			if err := json.Unmarshal(b, &c.body); err != nil {
				t.Errorf("request body is not JSON: %s", b)
			}
		}
		calls = append(calls, c)
		io.WriteString(w, reply)
	}))
	defer srv.Close()
	t.Setenv("PARALLEL_API_KEY", "test-key")
	t.Setenv("PARALLEL_BASE_URL", srv.URL)
	t.Setenv("PARALLEL_CLI_HOME", t.TempDir())

	resetFlags(rootCmd)
	quietWarnings = nil
	var out, errb bytes.Buffer
	stdout, stderr = &out, &errb
	defer func() { stdout, stderr = os.Stdout, os.Stderr }()
	rootCmd.SetArgs(args)
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errb)
	err := rootCmd.Execute()
	return out.String(), errb.String(), calls, err
}

const searchReply = `{"search_id":"s","session_id":"sess_1","results":[
 {"url":"https://go.dev/blog/go1.27","title":" Go 1.27 is released","publish_date":"2026-08-19","excerpts":["Go 1.27 adds X.\nAnd Y."]},
 {"url":"https://example.com/o","title":null,"excerpts":[]}],
 "usage":[{"name":"sku_search","count":1}],"warnings":null}`

func TestSearchBodyAndMarkdown(t *testing.T) {
	out, errOut, calls, err := run(t, searchReply, "search", "go", "release", "-q", "go 1.27", "-q", "golang release",
		"--mode", "fast", "-n", "3", "--include-domain", "go.dev", "--after", "2026-01-01", "--excerpt-chars", "500", "--max-age", "600", "--country", "pl")
	if err != nil {
		t.Fatal(err)
	}
	c := calls[0]
	if c.method != "POST" || c.path != "/v1/search" {
		t.Fatalf("call %s %s", c.method, c.path)
	}
	if c.headers.Get("x-api-key") != "test-key" {
		t.Fatalf("api key header missing")
	}
	b, _ := json.Marshal(c.body)
	want := `{"advanced_settings":{"excerpt_settings":{"max_chars_per_result":500},"fetch_policy":{"max_age_seconds":600},"location":"PL","max_results":3,"source_policy":{"after_date":"2026-01-01","include_domains":["go.dev"]}},"mode":"fast","objective":"go release","search_queries":["go 1.27","golang release"]}`
	if string(b) != want {
		t.Fatalf("body\n got %s\nwant %s", b, want)
	}
	for _, s := range []string{"### 1. Go 1.27 is released", "https://go.dev/blog/go1.27 · 2026-08-19", "> Go 1.27 adds X.\n> And Y.", "### 2. https://example.com/o"} {
		if !strings.Contains(out, s) {
			t.Errorf("markdown missing %q:\n%s", s, out)
		}
	}
	if !strings.Contains(errOut, "(usage sku_search=1)") || !strings.Contains(errOut, "(session sess_1)") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestSearchObjectiveIsDefaultQuery(t *testing.T) {
	_, _, calls, err := run(t, searchReply, "search", "parallel web systems")
	if err != nil {
		t.Fatal(err)
	}
	if q := calls[0].body["search_queries"].([]any); len(q) != 1 || q[0] != "parallel web systems" {
		t.Fatalf("queries = %v", q)
	}
	if _, ok := calls[0].body["advanced_settings"]; ok {
		t.Fatalf("unexpected advanced_settings")
	}
}

func TestSearchNeedsInput(t *testing.T) {
	if _, _, _, err := run(t, searchReply, "search"); err == nil {
		t.Fatal("want error without objective or -q")
	}
	if _, _, _, err := run(t, searchReply, "search", "x", "--include-domain", "a.com", "--exclude-domain", "b.com"); err == nil {
		t.Fatal("want include/exclude conflict")
	}
	if _, _, _, err := run(t, searchReply, "search", "x", "--after", "2026/01/01"); err == nil {
		t.Fatal("want date format error")
	}
}

func TestSearchTableTrimsTitle(t *testing.T) {
	out, _, _, err := run(t, searchReply, "search", "x", "--format", "table")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "| Go 1.27 is released | https://go.dev/blog/go1.27 | 2026-08-19 |") {
		t.Fatalf("table:\n%s", out)
	}
}

const extractReply = `{"extract_id":"e","results":[{"url":"https://example.com","title":"Example","excerpts":[""],"full_content":"Body text."}],
 "errors":[{"url":"https://bad.invalid","error_type":"connect_error"}],
 "warnings":[{"type":"warning","message":"Neither objective nor search_queries were provided, provide at least one."}]}`

func TestExtractDefaultsToFullContentOnly(t *testing.T) {
	out, errOut, calls, err := run(t, extractReply, "extract", "https://example.com", "https://bad.invalid")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(calls[0].body["advanced_settings"])
	if string(b) != `{"excerpt_settings":{"max_chars_per_result":0},"full_content":true}` {
		t.Fatalf("advanced_settings = %s", b)
	}
	if !strings.Contains(out, "Body text.") {
		t.Fatalf("out = %s", out)
	}
	if strings.Contains(errOut, "Neither objective") {
		t.Errorf("intentional warning echoed: %s", errOut)
	}
	if !strings.Contains(errOut, "! https://bad.invalid: connect_error") {
		t.Errorf("per-URL error missing: %s", errOut)
	}
}

func TestExtractWithObjective(t *testing.T) {
	_, _, calls, err := run(t, extractReply, "extract", "https://example.com", "--objective", "pricing", "--full-chars", "1000")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(calls[0].body)
	if string(b) != `{"advanced_settings":{"full_content":{"max_chars_per_result":1000}},"objective":"pricing","urls":["https://example.com"]}` {
		t.Fatalf("body = %s", b)
	}
}

func TestExtractAllFailed(t *testing.T) {
	_, _, _, err := run(t, `{"results":[],"errors":[{"url":"u","error_type":"timeout"}]}`, "extract", "u")
	if err == nil {
		t.Fatal("want error when no URL extracted")
	}
}

const taskResultReply = `{"run":{"run_id":"trun_1","status":"completed","processor":"lite"},
 "output":{"type":"json","content":{"output":"About 3.05 trillion USD."},
  "basis":[{"field":"output","confidence":"high","citations":[{"url":"https://worldbank.org/x"}]}]}}`

func TestTaskRunSchemaAndBetas(t *testing.T) {
	out, _, calls, err := run(t, `{"run_id":"trun_1","status":"queued"}`, "task", "run", "Stripe", "-p", "core",
		"--schema", `{"type":"object","properties":{"ceo":{"type":"string"},"hq":{"type":"string"}}}`,
		"--mcp", "docs=https://mcp.example/sse", "--exclude-domain", "wikipedia.org")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "trun_1" {
		t.Fatalf("out = %q", out)
	}
	c := calls[0]
	if c.path != "/v1/tasks/runs" || c.headers.Get("parallel-beta") != betaMCP {
		t.Fatalf("path %s beta %q", c.path, c.headers.Get("parallel-beta"))
	}
	b, _ := json.Marshal(c.body["task_spec"])
	if string(b) != `{"output_schema":{"json_schema":{"additionalProperties":false,"properties":{"ceo":{"type":"string"},"hq":{"type":"string"}},"required":["ceo","hq"],"type":"object"},"type":"json"}}` {
		t.Fatalf("task_spec = %s", b)
	}
	b, _ = json.Marshal(c.body["mcp_servers"])
	if string(b) != `[{"name":"docs","type":"url","url":"https://mcp.example/sse"}]` {
		t.Fatalf("mcp = %s", b)
	}
}

func TestTaskResultUnwrapsAutoOutput(t *testing.T) {
	out, _, calls, err := run(t, taskResultReply, "task", "result", "trun_1")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].path != "/v1/tasks/runs/trun_1/result" || !strings.HasPrefix(calls[0].query, "timeout=") {
		t.Fatalf("call %s?%s", calls[0].path, calls[0].query)
	}
	for _, s := range []string{"trun_1 · lite · completed", "\nAbout 3.05 trillion USD.\n", "- output [high]: https://worldbank.org/x"} {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q:\n%s", s, out)
		}
	}
	if strings.Contains(out, "```json") {
		t.Errorf("single text output should not render as JSON:\n%s", out)
	}
}

func TestReadInputs(t *testing.T) {
	got, err := readInputs("Adyen\n{\"company\":\"Mollie\"}\n\n\"quoted\"\n")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if string(b) != `["Adyen",{"company":"Mollie"},"\"quoted\""]` {
		t.Fatalf("inputs = %s", b)
	}
	got, _ = readInputs(`["a",{"b":1}]`)
	if len(got) != 2 {
		t.Fatalf("array inputs = %v", got)
	}
}

func TestAskBodyAndCitations(t *testing.T) {
	reply := `{"id":"resp_1","status":"completed","output":[
	 {"type":"web_search_call","id":"ws1"},
	 {"type":"message","content":[{"type":"output_text","text":"Go 1.27.2.","annotations":[
	  {"type":"url_citation","url":"https://go.dev/dl","title":"Downloads"},{"type":"url_citation","url":"https://go.dev/dl","title":"Downloads"}]}]}]}`
	out, errOut, calls, err := run(t, reply, "ask", "latest", "go", "-e", "low", "--include-domain", "go.dev")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(calls[0].body)
	if string(b) != `{"input":"latest go","model":"parallel","reasoning":{"effort":"low"},"tools":[{"filters":{"allowed_domains":["go.dev"]},"type":"web_search"}]}` {
		t.Fatalf("body = %s", b)
	}
	if calls[0].headers.Get("Authorization") != "Bearer test-key" {
		t.Errorf("bearer auth missing")
	}
	if !strings.Contains(out, "Go 1.27.2.\n\nSources:\n1. Downloads — https://go.dev/dl\n") || strings.Count(out, "go.dev/dl") != 1 {
		t.Fatalf("out:\n%s", out)
	}
	if !strings.Contains(errOut, "resp_1 · 1 web calls") {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestFindAllExplicitSpec(t *testing.T) {
	_, _, calls, err := run(t, `{"findall_id":"fa_1","status":{"status":"queued"}}`, "findall", "run", "Berlin devtools",
		"--entity", "companies", "--condition", "devtools=Builds developer tools", "--condition", "In Berlin", "-n", "7", "-g", "base")
	if err != nil {
		t.Fatal(err)
	}
	c := calls[0]
	if c.path != "/v1beta/findall/runs" || c.headers.Get("parallel-beta") != betaFindAll {
		t.Fatalf("path %s beta %q", c.path, c.headers.Get("parallel-beta"))
	}
	b, _ := json.Marshal(c.body)
	if string(b) != `{"entity_type":"companies","generator":"base","match_conditions":[{"description":"Builds developer tools","name":"devtools"},{"description":"In Berlin","name":"condition_2"}],"match_limit":7,"objective":"Berlin devtools"}` {
		t.Fatalf("body = %s", b)
	}
}

func TestFindAllOutputValue(t *testing.T) {
	cases := []struct {
		in   any
		want any
	}{
		{map[string]any{"type": "match_condition", "value": "", "is_matched": true}, "yes"},
		{map[string]any{"type": "match_condition", "value": "", "is_matched": false}, "no"},
		{map[string]any{"type": "match_condition", "value": "Krakow, PL", "is_matched": true}, "Krakow, PL"},
		{map[string]any{"type": "enrichment", "value": "42"}, "42"},
		{"plain", "plain"},
	}
	for _, c := range cases {
		if got := outputValue(c.in); got != c.want {
			t.Errorf("outputValue(%v) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestMonitorCreate(t *testing.T) {
	reply := `{"monitor_id":"monitor_1","type":"event_stream","status":"active","frequency":"1d","processor":"lite","settings":{"query":"q"}}`
	out, _, calls, err := run(t, reply, "monitor", "create", "Polish", "AI", "rounds", "--backfill")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(calls[0].body)
	if string(b) != `{"frequency":"1d","processor":"lite","settings":{"include_backfill":true,"query":"Polish AI rounds"},"type":"event_stream"}` {
		t.Fatalf("body = %s", b)
	}
	if !strings.Contains(out, "| monitor_1 | event_stream | active | 1d | lite | q |") {
		t.Fatalf("out:\n%s", out)
	}
}

func TestMonitorUpdateOnlySetFields(t *testing.T) {
	_, _, calls, err := run(t, `{"monitor_id":"m"}`, "monitor", "update", "m", "--frequency", "12h")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(calls[0].body)
	if calls[0].path != "/v1/monitors/m/update" || string(b) != `{"frequency":"12h"}` {
		t.Fatalf("%s %s", calls[0].path, b)
	}
	if _, _, _, err := run(t, `{}`, "monitor", "update", "m"); err == nil {
		t.Fatal("want error with nothing to update")
	}
}

func TestAPIPassthrough(t *testing.T) {
	out, _, calls, err := run(t, `{"ok":true}`, "api", "post", "v1beta/memory/retrieve", "-d", `{"k":1}`, "-q", "a=b", "-H", "parallel-beta:x")
	if err != nil {
		t.Fatal(err)
	}
	c := calls[0]
	if c.method != "POST" || c.path != "/v1beta/memory/retrieve" || c.query != "a=b" || c.headers.Get("parallel-beta") != "x" {
		t.Fatalf("call %+v", c)
	}
	if strings.TrimSpace(out) != `{"ok":true}` {
		t.Fatalf("out = %s", out)
	}
}

func TestConfigProfiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PARALLEL_CLI_HOME", home)
	t.Setenv("PARALLEL_API_KEY", "")
	resetFlags(rootCmd)
	var out bytes.Buffer
	stdout, stderr = &out, io.Discard
	stdin = strings.NewReader("key-personal-1234\n")
	defer func() { stdout, stderr, stdin = os.Stdout, os.Stderr, os.Stdin }()
	rootCmd.SetArgs([]string{"--config", "personal", "config", "init"})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(home + "/personal/config.yaml")
	if err != nil || !strings.Contains(string(data), "key-personal-1234") {
		t.Fatalf("config file: %s %v", data, err)
	}
	st, _ := os.Stat(home + "/personal/config.yaml")
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
}

func TestFindAllCancelEmptyBody(t *testing.T) {
	out, _, calls, err := run(t, ``, "findall", "cancel", "fa_1")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].path != "/v1beta/findall/runs/fa_1/cancel" || strings.TrimSpace(out) != "fa_1 cancelled" {
		t.Fatalf("%s → %q", calls[0].path, out)
	}
}

func TestFindAllExtendPrintsLimit(t *testing.T) {
	out, _, calls, err := run(t, `{"objective":"o","entity_type":"companies","match_limit":10}`, "findall", "extend", "fa_1", "--more", "5")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].body["additional_match_limit"] != float64(5) || !strings.Contains(out, "match limit now 10") {
		t.Fatalf("body %v out %q", calls[0].body, out)
	}
}

func TestPlainHTTPBaseURLRefusedBeforeAnyRequest(t *testing.T) {
	t.Setenv("PARALLEL_API_KEY", "test-key")
	t.Setenv("PARALLEL_BASE_URL", "http://proxy.example.com")
	t.Setenv("PARALLEL_CLI_HOME", t.TempDir())
	resetFlags(rootCmd)
	var out, errb bytes.Buffer
	stdout, stderr = &out, &errb
	defer func() { stdout, stderr = os.Stdout, os.Stderr }()
	rootCmd.SetArgs([]string{"search", "go"})
	rootCmd.SetOut(&out)
	rootCmd.SetErr(&errb)
	err := rootCmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "plain http") {
		t.Fatalf("err = %v", err)
	}
}
