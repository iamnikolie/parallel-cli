package cmd

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/iamnikolie/parallel-cli/internal/client"
	"github.com/spf13/cobra"
)

// decide wraps the Decisions API: closed questions about a record, answered
// from web evidence with probabilities instead of prose.

var (
	decideState       string
	decideIf          []string
	decideChoice      string
	decideOptions     []string
	decideQuestions   string
	decideInputs      string
	decideConcurrency int
	decideAfter       string
	decideCountry     string
	decideNoExcerpts  bool
)

var questionName = regexp.MustCompile(`^([A-Za-z0-9_-]+)=(.+)$`)

// named splits "[name=]question"; an unnamed question gets def.
func named(s, def string) (string, string) {
	if m := questionName.FindStringSubmatch(s); m != nil {
		return m[1], m[2]
	}
	return def, s
}

func buildQuestions() (any, error) {
	if decideQuestions != "" {
		if len(decideIf) > 0 || decideChoice != "" || len(decideOptions) > 0 {
			return nil, fmt.Errorf("--questions replaces --if, --choice and --option; use one or the other")
		}
		return readJSONArg("questions", decideQuestions)
	}
	qs := map[string]any{}
	for i, s := range decideIf {
		name, text := named(s, "q"+strconv.Itoa(i+1))
		if qs[name] != nil {
			return nil, fmt.Errorf("--if: question name %q is used twice", name)
		}
		qs[name] = map[string]any{"type": "noul", "instructions": text}
	}
	if decideChoice == "" && len(decideOptions) > 0 {
		return nil, fmt.Errorf("--option needs --choice")
	}
	if decideChoice != "" {
		name, text := named(decideChoice, "choice")
		if qs[name] != nil {
			return nil, fmt.Errorf("--choice: question name %q is used twice", name)
		}
		criteria := map[string]any{}
		for _, o := range decideOptions {
			key, desc, ok := strings.Cut(o, "=")
			if !ok || key == "" || desc == "" {
				return nil, fmt.Errorf("--option wants key=when it applies, got %q", o)
			}
			criteria[key] = desc
		}
		if len(criteria) < 2 {
			return nil, fmt.Errorf("--choice needs at least two different --option key=when it applies")
		}
		qs[name] = map[string]any{"type": "choice", "instructions": text, "criteria": criteria}
	}
	if len(qs) == 0 {
		return nil, fmt.Errorf("ask something: --if \"question\", --choice \"question\" with --option, or --questions JSON")
	}
	return qs, nil
}

func buildDecideBody() (map[string]any, error) {
	qs, err := buildQuestions()
	if err != nil {
		return nil, err
	}
	body := map[string]any{"questions": qs}
	adv := map[string]any{}
	if decideAfter != "" {
		if !dateOnly(decideAfter) {
			return nil, fmt.Errorf("--after wants YYYY-MM-DD, got %q", decideAfter)
		}
		adv["after_date"] = decideAfter
	}
	if decideCountry != "" {
		adv["location"] = strings.ToLower(decideCountry)
	}
	if decideNoExcerpts {
		adv["include_excerpts"] = false
	}
	if len(adv) > 0 {
		body["advanced_settings"] = adv
	}
	return body, nil
}

func decideOnce(cmd *cobra.Command, body map[string]any, state any) (map[string]any, error) {
	req := map[string]any{"state": state}
	for k, v := range body {
		req[k] = v
	}
	ctx, cancel := reqCtx(cmd)
	defer cancel()
	raw, err := cli.Do(ctx, client.Request{Method: http.MethodPost, Path: "/v1/decisions", Body: req})
	if err != nil {
		return nil, err
	}
	return decodeObject(raw)
}

// answerValue reduces an answer to its value and how probable it is. A refusal
// stays a refusal: it must never read as "no" or as the first option.
func answerValue(a map[string]any) (value, prob string) {
	switch t := str(a, "type"); t {
	case "noul", "score":
		return str(a, t), ""
	case "choice":
		c := str(a, "choice")
		p, _ := a["probabilities"].(map[string]any)
		return c, str(p, c)
	default:
		return t, ""
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func writeDecision(w io.Writer, v map[string]any) {
	answers, _ := v["answers"].(map[string]any)
	for _, name := range sortedKeys(answers) {
		a, _ := answers[name].(map[string]any)
		value, _ := answerValue(a)
		line := "- " + name + ": " + value
		switch str(a, "type") {
		case "noul":
			line = "- " + name + ": probability true " + value
		case "score":
			if p, _ := a["probabilities"].(map[string]any); len(p) > 0 {
				line += fmt.Sprintf(" of %d", len(p)-1)
			}
		case "choice":
			p, _ := a["probabilities"].(map[string]any)
			line += " (" + rankedProbabilities(p) + ")"
		}
		fmt.Fprintln(w, line)
	}
	writeCitations(w, objects(v["citations"]))
}

// rankedProbabilities lists options from most to least likely, dropping zeros.
func rankedProbabilities(p map[string]any) string {
	type opt struct {
		key string
		p   float64
	}
	var opts []opt
	for _, k := range sortedKeys(p) {
		if f, err := strconv.ParseFloat(str(p, k), 64); err == nil && f > 0 {
			opts = append(opts, opt{k, f})
		}
	}
	sort.SliceStable(opts, func(i, j int) bool { return opts[i].p > opts[j].p })
	parts := make([]string, len(opts))
	for i, o := range opts {
		parts[i] = o.key + " " + strconv.FormatFloat(o.p, 'f', -1, 64)
	}
	return strings.Join(parts, ", ")
}

// decideBatch sends one request per input. A failed row is reported and does
// not stop the others.
func decideBatch(cmd *cobra.Command, body map[string]any, inputs []any) error {
	type result struct {
		v   map[string]any
		err error
	}
	results := make([]result, len(inputs))
	sem := make(chan struct{}, max(decideConcurrency, 1))
	var wg sync.WaitGroup
	for i, in := range inputs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			results[i].v, results[i].err = decideOnce(cmd, body, in)
		}()
	}
	wg.Wait()

	rows := make([]map[string]any, len(inputs))
	cols := []string{"input"}
	seen := map[string]bool{}
	failed := 0
	for i, r := range results {
		row := map[string]any{"input": inputs[i]}
		rows[i] = row
		if r.err != nil {
			failed++
			row["error"] = r.err.Error()
			fmt.Fprintf(stderr, "! input %d: %s\n", i+1, r.err)
			continue
		}
		if format() == "json" && len(fieldsFlag) == 0 {
			row["decision"] = r.v
			continue
		}
		answers, _ := r.v["answers"].(map[string]any)
		for _, name := range sortedKeys(answers) {
			a, _ := answers[name].(map[string]any)
			value, prob := answerValue(a)
			row[name] = value
			add := []string{name}
			if prob != "" {
				row[name+"_p"] = prob
				add = append(add, name+"_p")
			}
			for _, c := range add {
				if !seen[c] {
					seen[c] = true
					cols = append(cols, c)
				}
			}
		}
	}
	if failed > 0 {
		cols = append(cols, "error")
	}
	if err := emitRows(rows, cols); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d inputs failed", failed, len(inputs))
	}
	return nil
}

var decideCmd = &cobra.Command{
	Use:   "decide [context]",
	Short: "Closed questions answered from web evidence, with probabilities (~1s)",
	Example: `  para decide "Clay, https://www.clay.com" --if "has_cli=Does Clay offer an official CLI?"
  para decide --state '{"company":"Clay"}' --choice "stage=What is its funding stage?" \
    --option "early=Seed or Series A" --option "late=Series B or later" --option "unknown=Evidence is insufficient"
  para decide --inputs @rows.jsonl --questions @questions.json --format csv`,
	Args: cobra.ArbitraryArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		body, err := buildDecideBody()
		if err != nil {
			return err
		}
		text := strings.Join(args, " ")
		given := 0
		for _, s := range []string{text, decideState, decideInputs} {
			if s != "" {
				given++
			}
		}
		if given != 1 {
			return fmt.Errorf("give the record once: as text, --state JSON or --inputs rows")
		}
		if decideInputs != "" {
			inputs, err := readInputs(decideInputs)
			if err != nil {
				return err
			}
			if len(inputs) == 0 {
				return fmt.Errorf("--inputs has no rows")
			}
			return decideBatch(cmd, body, inputs)
		}
		var state any
		if decideState != "" {
			state, err = readJSONArg("state", decideState)
		} else {
			state, err = readArg(text)
		}
		if err != nil {
			return err
		}
		v, err := decideOnce(cmd, body, state)
		if err != nil {
			return err
		}
		if format() == "json" {
			if len(fieldsFlag) > 0 {
				return writeJSON(stdout, project(v, fieldsFlag))
			}
			return writeJSON(stdout, v)
		}
		writeDecision(stdout, v)
		return nil
	},
}

func init() {
	fl := decideCmd.Flags()
	fl.StringVar(&decideState, "state", "", "the record as JSON (instead of text): inline, @file or -")
	fl.StringArrayVar(&decideIf, "if", nil, "true/false question, [name=]question (repeat); answers a probability")
	fl.StringVar(&decideChoice, "choice", "", "pick-one question, [name=]question; needs --option")
	fl.StringArrayVar(&decideOptions, "option", nil, "choice option, key=when it applies (repeat; add an \"unknown\" one)")
	fl.StringVar(&decideQuestions, "questions", "", "full questions JSON (noul, choice, score; up to 100): inline, @file or -")
	fl.StringVar(&decideInputs, "inputs", "", "many records, one request each: JSON array, JSONL or lines; inline, @file or -")
	fl.IntVar(&decideConcurrency, "concurrency", 5, "requests in flight with --inputs")
	fl.StringVar(&decideAfter, "after", "", "only evidence published on/after this date (YYYY-MM-DD)")
	fl.StringVar(&decideCountry, "country", "", "two-letter country code for the evidence search")
	fl.BoolVar(&decideNoExcerpts, "no-excerpts", false, "leave evidence excerpts out of --json")
	rootCmd.AddCommand(decideCmd)
}
