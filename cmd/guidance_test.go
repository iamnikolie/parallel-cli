package cmd

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSearchObjectiveWarning(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"fallback", []string{"search", "research goal"}, 1},
		{"fallback json", []string{"search", "research goal", "--json"}, 1},
		{"explicit queries", []string{"search", "research goal", "-q", "short keyword query"}, 0},
		{"queries only", []string{"search", "-q", "short keyword query"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, calls, err := run(t, searchReply, tc.args...)
			if err != nil {
				t.Fatal(err)
			}
			warning := "warning: objective sent as the only query; add 1-3 short -q keyword queries"
			if got := strings.Count(errOut, warning); got != tc.want {
				t.Fatalf("warning count %d, want %d: %s", got, tc.want, errOut)
			}
			if len(calls) != 1 || strings.Contains(out, warning) {
				t.Fatalf("calls = %d, stdout = %s", len(calls), out)
			}
			if strings.Contains(tc.name, "json") {
				assertJSONBytes(t, out, searchReply)
			}
		})
	}
}

const confidenceReply = `{"run_id":"run_sample","run":{"run_id":"run_sample","status":"completed","processor":"base"},"output":{"type":"json","content":{"known":"yes","uncertain":null,"partial":"maybe","unrated":null},"basis":[{"field":"known","confidence":"high","citations":[{"url":"https://example.com/source"}]},{"field":"uncertain","confidence":"low","citations":[]},{"field":"partial","confidence":"medium"},{"field":"unrated","confidence":null}]}}`

func TestTaskConfidenceWithoutCitations(t *testing.T) {
	for _, args := range [][]string{
		{"task", "run", "sample entity", "--wait"},
		{"task", "result", "run_sample"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			out, _, _, err := run(t, confidenceReply, args...)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{
				"- known [high]: https://example.com/source",
				"- uncertain [low]:", "- partial [medium]:",
				"- unrated [confidence unavailable]:",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("missing %q in %s", want, out)
				}
			}
			jsonArgs := append(append([]string{}, args...), "--json")
			jsonOut, _, _, err := run(t, confidenceReply, jsonArgs...)
			if err != nil {
				t.Fatal(err)
			}
			assertJSONBytes(t, jsonOut, confidenceReply)
		})
	}
}

// JSON output keeps the existing compact encoding, including every API field.
func assertJSONBytes(t *testing.T, got, reply string) {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(reply), &v); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want)+"\n" {
		t.Fatalf("JSON bytes changed: got %q, want %q", got, string(want)+"\n")
	}
}

func TestFindAllHelpRecommendsPreview(t *testing.T) {
	out, _, calls, err := run(t, "{}", "findall", "run", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Start with -g preview") || len(calls) != 0 {
		t.Fatalf("help = %s, calls = %d", out, len(calls))
	}
	if faGenerator != "core" {
		t.Fatalf("default generator changed: %q", faGenerator)
	}
}
