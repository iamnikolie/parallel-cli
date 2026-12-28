package cmd

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func bodyJSON(t *testing.T, c call) string {
	t.Helper()
	b, err := json.Marshal(c.body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func wantAll(t *testing.T, out string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(out, s) {
			t.Errorf("missing %q in:\n%s", s, out)
		}
	}
}

func TestPollDelay(t *testing.T) {
	limit := 10 * time.Second
	for _, tc := range []struct{ elapsed, limit, want time.Duration }{
		{0, limit, time.Second},
		{15 * time.Second, limit, time.Second},
		{80 * time.Second, limit, 4 * time.Second},
		{time.Hour, limit, limit},
		{0, 200 * time.Millisecond, 200 * time.Millisecond},
	} {
		if got := pollDelay(tc.elapsed, tc.limit); got != tc.want {
			t.Errorf("pollDelay(%s, %s) = %s, want %s", tc.elapsed, tc.limit, got, tc.want)
		}
	}
}

const decideReply = `{"mode":"fast","decision_id":"d","answers":{
 "relation":{"type":"choice","choice":"same","probabilities":{"same":0.75,"unrelated":0.24,"unknown":0.01,"parent":0}},
 "cli":{"type":"noul","noul":0.98},"fit":{"type":"score","score":1.7,"probabilities":{"0":0.1,"1":0.1,"2":0.8}},
 "blocked":{"type":"refusal"}},"usage":{"input_tokens":1,"output_tokens":0},
 "citations":[{"url":"https://a.example","title":"A","excerpts":[]}]}`

func TestDecideBodyAndMarkdown(t *testing.T) {
	out, _, calls, err := run(t, decideReply, "decide", "Clay", "--if", "cli=Has a CLI?", "--if", "Is x=y?",
		"--choice", "relation=How related?", "--option", "same=One company", "--option", "unrelated=No link", "--after", "2026-01-01", "--country", "PL")
	if err != nil {
		t.Fatal(err)
	}
	if calls[0].path != "/v1/decisions" {
		t.Fatalf("path %s", calls[0].path)
	}
	want := `{"advanced_settings":{"after_date":"2026-01-01","location":"pl"},"questions":{"cli":{"instructions":"Has a CLI?","type":"noul"},"q2":{"instructions":"Is x=y?","type":"noul"},"relation":{"criteria":{"same":"One company","unrelated":"No link"},"instructions":"How related?","type":"choice"}},"state":"Clay"}`
	if got := bodyJSON(t, calls[0]); got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "- relation: same (same 0.75, unrelated 0.24, unknown 0.01)", "- cli: probability true 0.98", "- fit: 1.7 of 2", "- blocked: refusal", "https://a.example")
}

func TestDecideBatch(t *testing.T) {
	out, _, calls, err := run(t, decideReply, "decide", "--inputs", "{\"n\":\"a\"}\n{\"n\":\"b\"}", "--if", "x?", "--concurrency", "1", "--format", "csv")
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || bodyJSON(t, calls[1]) != `{"questions":{"q1":{"instructions":"x?","type":"noul"}},"state":{"n":"b"}}` {
		t.Fatalf("calls %+v", calls)
	}
	wantAll(t, out, "input,blocked,cli,fit,relation,relation_p\n", ",refusal,0.98,1.7,same,0.75\n")
}

func TestDecideBatchReportsFailures(t *testing.T) {
	out, errOut, _, err := run(t, `not json`, "decide", "--inputs", "a\nb", "--if", "x?", "--concurrency", "1", "--json")
	if err == nil || !strings.Contains(err.Error(), "2 of 2 inputs failed") {
		t.Fatalf("err = %v", err)
	}
	wantAll(t, out, `"error":`)
	wantAll(t, errOut, "! input 2:")
}

func TestDecideRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{
		{"decide", "x"},
		{"decide", "--if", "q?"},
		{"decide", "x", "--state", "{}", "--if", "q?"},
		{"decide", "x", "--choice", "q?", "--option", "a=only one"},
		{"decide", "x", "--option", "a=b"},
		{"decide", "x", "--if", "a=1?", "--if", "a=2?"},
		{"decide", "x", "--questions", "{}", "--if", "q?"},
	} {
		if _, _, calls, err := run(t, decideReply, args...); err == nil || len(calls) != 0 {
			t.Errorf("%v: err = %v, calls = %d", args, err, len(calls))
		}
	}
}

func TestPlaces(t *testing.T) {
	reply := `{"results":[{"name":"TORI Ramen","rating":"excellent","distance_km":3.88,"open_now":false,"address":"Hoża 27A","url":"https://t.example"}]}`
	out, _, calls, err := run(t, reply, "places", "ramen", "--near", "Warsaw", "--country", "pl", "--open-now", "-n", "3")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"advanced_settings":{"max_results":3},"location":{"country_code":"PL","near":"Warsaw"},"open_now":true,"query":"ramen"}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "1. **TORI Ramen** — excellent · 3.88 km · closed now", "Hoża 27A", "https://t.example")

	_, _, calls, err = run(t, reply, "places", "ramen", "--lat", "0", "--lng", "30.5")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"location":{"latitude":0,"longitude":30.5},"query":"ramen"}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	for _, args := range [][]string{{"--near", "Warsaw"}, {"--lat", "1"}, {"--near", "W", "--country", "PL", "--lat", "1", "--lng", "1"}} {
		if _, _, _, err := run(t, reply, append([]string{"places", "ramen"}, args...)...); err == nil {
			t.Errorf("%v: want a location error", args)
		}
	}
}

func TestShopping(t *testing.T) {
	reply := `{"results":[{"title":"WH-1000XM6","price":1249.0,"original_price":1500,"currency":"PLN","merchant":"s.pl","availability":"in_stock","url":"https://s.pl/x","offers":[{"price":1300,"currency":"PLN","merchant":"o.pl","url":"https://o.pl/x"}]}]}`
	out, _, calls, err := run(t, reply, "shopping", "-q", "WH-1000XM6", "--country", "PL", "--max-price", "1500", "-n", "2")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"advanced_settings":{"location":"pl","max_results":2},"max_price":1500,"search_queries":["WH-1000XM6"]}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "PLN (was 1500) · s.pl · in_stock", "https://s.pl/x", "also: 1300 PLN · o.pl")
}

func TestFlights(t *testing.T) {
	leg := `{"departure_airport":"WAW","departure_time":"2027-02-10 17:55","arrival_airport":"LIS","arrival_time":"2027-02-10 21:20","duration_minutes":265,"stops":1,"segments":[{"flight_number":"TP 1"},{"flight_number":"TP 2"}],"layovers":[{"airport":"OPO"}]}`
	reply := `{"results":[{"price":210.8,"url":"https://f.example","outbound":` + leg + `}]}`
	out, _, calls, err := run(t, reply, "flights", "waw", "lis", "--depart", "2027-02-10", "--max-stops", "0", "--currency", "eur")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"currency":"EUR","departure_date":"2027-02-10","destination":"LIS","max_stops":0,"origin":"WAW"}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "**210.8 EUR** — TP 1 + TP 2 · WAW 2027-02-10 17:55 → LIS 2027-02-10 21:20 · 4h25m · 1 stop via OPO")
	if _, _, _, err := run(t, reply, "flights", "WAW", "LIS"); err == nil {
		t.Error("want an error without --depart")
	}
}

func TestHotels(t *testing.T) {
	reply := `{"results":[{"name":"Casa","price_per_night":79.9,"total_price":160,"currency":"USD","hotel_class":4,"rating":"great","property_type":"hotel","free_cancellation":true,"url":"https://h.example"}]}`
	out, _, calls, err := run(t, reply, "hotels", "--near", "Lisbon", "--country", "PT", "--check-in", "2027-02-10", "--check-out", "2027-02-12", "--class", "4,5", "--child-age", "7")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"check_in_date":"2027-02-10","check_out_date":"2027-02-12","children_ages":[7],"hotel_classes":[4,5],"location":{"country_code":"PT","near":"Lisbon"}}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "**Casa** — 79.9 USD/night · 160 USD total · 4-star · great · hotel · free cancellation")
}

func TestExtractAdvancedAndLinks(t *testing.T) {
	reply := `{"extract_id":"e","session_id":"s","errors":[],"results":[{"url":"https://a.example","final_url":"https://a.example/2","excerpts":["x"],"links":["https://l.example"]}]}`
	out, _, calls, err := run(t, reply, "extract", "https://a.example", "--objective", "o", "--mode", "advanced", "--links", "--as-of", "2026-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"advanced_settings":{"fetch_policy":{"as_of":"2026-01-01"},"links":true},"mode":"advanced","objective":"o","urls":["https://a.example"]}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	if timeout != 10*time.Minute {
		t.Errorf("timeout = %s", timeout)
	}
	wantAll(t, out, "read from: https://a.example/2", "Links (1):\n- https://l.example")
}

func TestSearchPageImagesAndCombinedDomains(t *testing.T) {
	reply := `{"search_id":"s","session_id":"s","results":[{"url":"https://a.example","excerpts":[],"image_url":"https://a.example/i.png"}]}`
	out, _, calls, err := run(t, reply, "search", "-q", "x", "--image-url", "--include-domain", "a.example", "--exclude-domain", "a.example/old")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bodyJSON(t, calls[0]), `{"advanced_settings":{"source_policy":{"exclude_domains":["a.example/old"],"include_domains":["a.example"]}},"include_image_url":true,"search_queries":["x"]}`; got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, out, "image: https://a.example/i.png")
}

func TestImagesSourcePolicy(t *testing.T) {
	_, _, calls, err := run(t, `{"results":[]}`, "images", "x", "--exclude-domain", "b.example")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, bodyJSON(t, calls[0]), `"source_policy":{"exclude_domains":["b.example"]}`)
}

func TestAskToolsAndFreshness(t *testing.T) {
	_, errOut, calls, err := run(t, `{"id":"r","effort_used":"low","reasoning":{"effort":"auto"},"output":[]}`, "ask", "q", "-e", "auto", "--max-age", "600",
		"--mcp", "docs=https://m.example/mcp", "--mcp", "https://n.example/mcp?k=v", "--data-source", "pubmed", "--include-domain", "a.example")
	if err != nil {
		t.Fatal(err)
	}
	want := `{"data_sources":{"free":["pubmed"]},"fetch_policy":{"max_age_seconds":600},"input":"q","model":"parallel","reasoning":{"effort":"auto"},"tools":[{"filters":{"allowed_domains":["a.example"]},"type":"web_search"},{"require_approval":"never","server_label":"docs","server_url":"https://m.example/mcp","type":"mcp"},{"require_approval":"never","server_label":"mcp2","server_url":"https://n.example/mcp?k=v","type":"mcp"}]}`
	if got := bodyJSON(t, calls[0]); got != want {
		t.Fatalf("body\n got %s\nwant %s", got, want)
	}
	wantAll(t, errOut, "effort low")
}

func TestTaskDataSourcesAndFreshness(t *testing.T) {
	_, _, calls, err := run(t, `{"run_id":"r"}`, "task", "run", "x", "--data-source", "pubmed,chembl", "--paid-data-source", "carbonarc", "--max-age", "3600", "--country", "pl")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, bodyJSON(t, calls[0]), `"advanced_settings":{"data_sources":{"free":["pubmed","chembl"],"pay_per_use":["carbonarc"]},"fetch_policy":{"max_age_seconds":3600},"location":"PL"}`)
}
