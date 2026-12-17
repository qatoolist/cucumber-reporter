package report

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/qatoolist/cucumber-reporter/cucumber"
)

func parseRun(t *testing.T, scenarios ...string) []cucumber.Feature {
	t.Helper()
	raw := `[{"uri":"features/checkout.feature","keyword":"Feature","name":"Checkout","line":1,"elements":[` + strings.Join(scenarios, ",") + `]}]`
	features, err := cucumber.Parse(strings.NewReader(raw), cucumber.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	return features
}

func runOf(line int, name, status, evidence string) string {
	message := ""
	if status == "failed" {
		message = `,"error_message":"` + evidence + ` error"`
	}
	return fmt.Sprintf(`{"type":"scenario","keyword":"Scenario","name":%q,"line":%d,"steps":[{"keyword":"Then ","name":"the order is complete","line":%d,"result":{"status":%q,"duration":1000%s},"embeddings":[{"mime_type":"text/plain","data":"%s"}]}]}`,
		name, line, line+1, status, message, "ZXZpZGVuY2U=")
}

func TestJoinAttemptsKeepsBothResults(t *testing.T) {
	first := parseRun(t, runOf(3, "card", "passed", ""), runOf(7, "gift card", "failed", "first"), runOf(11, "refund", "passed", ""))
	rerun := parseRun(t, runOf(7, "gift card", "passed", ""))
	before, _ := json.Marshal([]any{first, rerun})
	joined, err := JoinAttempts(first, rerun)
	if err != nil {
		t.Fatal(err)
	}
	if after, _ := json.Marshal([]any{first, rerun}); string(after) != string(before) {
		t.Fatal("an argument was modified")
	}
	if !reflect.DeepEqual(ScenarioIDs(joined), ScenarioIDs(first)) {
		t.Fatal("navigation IDs changed", ScenarioIDs(joined))
	}
	outcomes, err := ScenarioOutcomes(joined, nil)
	if err != nil || !reflect.DeepEqual(outcomes, [][]string{{"passed", "passed", "passed"}}) {
		t.Fatal(outcomes, err)
	}
	page, err := Render(joined, Options{Version: OptionsVersion})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"first error", "(1 flaky)"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("plain report lacks %q", want)
		}
	}
	prepared, err := PrepareRun([]Input{{Name: "run", Features: joined}}, Options{Version: OptionsVersion}, RunConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Summary.Counts["flaky"] != 1 || prepared.Summary.Counts["passed"] != 3 {
		t.Error(prepared.Summary.Counts)
	}
	gated, err := PrepareRun([]Input{{Name: "run", Features: joined}}, Options{Version: OptionsVersion}, RunConfig{Gates: GatePolicy{Flaky: true}})
	if err != nil || len(gated.Summary.GateFailures) != 1 {
		t.Error("the flaky gate ignored the joined attempt", err)
	}
}

func TestJoinAttemptsNeverHidesAFailure(t *testing.T) {
	for _, tc := range []struct{ first, second, want string }{
		{"failed", "passed", "passed"},
		{"failed", "failed", "failed"},
		{"failed", "skipped", "failed"},
		{"failed", "pending", "failed"},
	} {
		joined, err := JoinAttempts(parseRun(t, runOf(7, "gift card", tc.first, "first")), parseRun(t, runOf(7, "gift card", tc.second, "second")))
		if err != nil {
			t.Fatal(err)
		}
		outcomes, err := ScenarioOutcomes(joined, nil)
		if err != nil || outcomes[0][0] != tc.want {
			t.Errorf("%s then %s: %v, %v", tc.first, tc.second, outcomes, err)
		}
		if _, err = PrepareRun([]Input{{Name: "run", Features: joined}}, Options{Version: OptionsVersion}, RunConfig{}); err != nil {
			t.Errorf("%s then %s: %v", tc.first, tc.second, err)
		}
	}
}

func TestJoinAttemptsAddsAThirdAttempt(t *testing.T) {
	joined := parseRun(t, runOf(7, "gift card", "failed", "first"))
	for _, next := range []string{runOf(7, "gift card", "failed", "second"), runOf(7, "gift card", "passed", "")} {
		var err error
		if joined, err = JoinAttempts(joined, parseRun(t, next)); err != nil {
			t.Fatal(err)
		}
	}
	prepared, err := PrepareRun([]Input{{Name: "run", Features: joined}}, Options{Version: OptionsVersion}, RunConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for _, meta := range prepared.Metadata {
		var got []string
		for _, a := range meta.Attempts {
			text := ""
			if len(a.Steps) > 0 {
				text = " " + a.Steps[0].Result.Error
			}
			got = append(got, fmt.Sprint(a.Number, " ", a.Status, text))
		}
		if want := []string{"0 failed first error", "1 failed second error", "2 passed"}; !reflect.DeepEqual(got, want) {
			t.Errorf("attempts %q, want %q", got, want)
		}
	}
}

// The captured Ruby run has Backgrounds, and its scenario on line 10 failed three times.
func TestJoinAttemptsWithBackgroundsAndRunnerRetries(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "testdata", "captured", "cucumber-ruby-9.2.1-retry", "retry.json"))
	if err != nil {
		t.Fatal(err)
	}
	parse := func() []cucumber.Feature {
		features, parseErr := cucumber.Parse(strings.NewReader(string(raw)), cucumber.Limits{})
		if parseErr != nil {
			t.Fatal(parseErr)
		}
		return features
	}
	attempts := func(features []cucumber.Feature) map[string]int {
		prepared, prepareErr := PrepareRun([]Input{{Name: "run", Features: features}}, Options{Version: OptionsVersion}, RunConfig{})
		if prepareErr != nil {
			t.Fatal(prepareErr)
		}
		out := map[string]int{}
		for id, meta := range prepared.Metadata {
			out[id] = len(meta.Attempts)
		}
		return out
	}
	rerun := parse()
	var repeated []cucumber.Scenario
	for i, s := range rerun[0].Elements {
		if s.Type == "scenario" && s.Line == 10 {
			repeated = append(repeated, rerun[0].Elements[i-1], s)
		}
	}
	rerun[0].Elements = repeated
	joined, err := JoinAttempts(parse(), rerun)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Render(joined, Options{Version: OptionsVersion}); err != nil {
		t.Fatal(err)
	}
	want := attempts(parse())
	for id, n := range want {
		if strings.HasSuffix(id, "-L10") {
			if n != 3 {
				t.Fatal("the captured run changed", want)
			}
			want[id] = 6
		}
	}
	if got := attempts(joined); !reflect.DeepEqual(got, want) {
		t.Errorf("attempts %v, want %v", got, want)
	}
}

func TestJoinAttemptsRefusesUnclearMatches(t *testing.T) {
	giftCard := runOf(7, "gift card", "failed", "first")
	background := `{"type":"background","keyword":"Background","name":"","line":2,"steps":[{"keyword":"Given ","name":"a cart","line":3,"result":{"status":"passed"}}]}`
	prepared, err := PrepareRun([]Input{{Name: "run", Features: parseRun(t, giftCard)}}, Options{Version: OptionsVersion}, RunConfig{})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ first, rerun []cucumber.Feature }{
		"unknown line":          {parseRun(t, giftCard), parseRun(t, runOf(8, "gift card", "passed", ""))},
		"renamed":               {parseRun(t, giftCard), parseRun(t, runOf(7, "gift card row 2", "passed", ""))},
		"first lists it twice":  {parseRun(t, giftCard, giftCard), parseRun(t, giftCard)},
		"rerun lists it twice":  {parseRun(t, giftCard), parseRun(t, giftCard, giftCard)},
		"Background only later": {parseRun(t, giftCard), parseRun(t, background, giftCard)},
		"nothing to rescue":     {parseRun(t, runOf(7, "gift card", "passed", "")), parseRun(t, giftCard)},
		"Background alone":      {parseRun(t, giftCard), parseRun(t, runOf(7, "gift card", "passed", ""), strings.Replace(background, "passed", "failed", 1))},
		"already prepared":      {prepared.Features, parseRun(t, giftCard)},
	} {
		if joined, err := JoinAttempts(tc.first, tc.rerun); !errors.Is(err, ErrInvalidInput) || joined != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestJoinAttemptsUsesTheRendererRuleForBackgrounds(t *testing.T) {
	setup := func(kind, status string) string {
		return fmt.Sprintf(`{"type":%q,"keyword":"Background","name":"","line":2,"steps":[{"keyword":"Given ","name":"a cart","line":3,"result":{"status":%q,"duration":1}}]}`, kind, status)
	}
	first := parseRun(t, setup("Background", "failed"), runOf(7, "gift card", "failed", "first"))
	rerun := parseRun(t, setup("background", "passed"), runOf(7, "gift card", "passed", ""))
	if _, err := JoinAttempts(first, rerun); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("a failed result that the renderer does not treat as a Background was dropped", err)
	}
}

func TestJoinAttemptsKeepsAFailedHook(t *testing.T) {
	const hook = `{"type":"scenario","keyword":"Scenario","name":"gift card","line":7,"after":[{"match":{"location":"hooks:1"},"result":{"status":"failed","duration":1,"error_message":"cleanup error"}}],"steps":[{"keyword":"Then ","name":"the order is complete","line":8,"result":{"status":"passed","duration":1}}]}`
	failed, passed := parseRun(t, hook), parseRun(t, runOf(7, "gift card", "passed", ""))
	joined, err := JoinAttempts(failed, passed)
	if err != nil {
		t.Fatal(err)
	}
	if page, e := Render(joined, Options{Version: OptionsVersion}); e != nil || !strings.Contains(string(page), "cleanup error") {
		t.Error("the first attempt's hook failure is not shown", e)
	}
	if joined, err = JoinAttempts(parseRun(t, runOf(7, "gift card", "failed", "first")), failed); err != nil {
		t.Fatal(err)
	}
	if outcomes, e := ScenarioOutcomes(joined, nil); e != nil || outcomes[0][0] != OutcomeFailed {
		t.Error("a rerun with a failed hook counts as passed", outcomes, e)
	}
}

func TestJoinedAttemptsAreRedacted(t *testing.T) {
	joined, err := JoinAttempts(parseRun(t, runOf(7, "gift card", "failed", "token-12345")), parseRun(t, runOf(7, "gift card", "passed", "")))
	if err != nil {
		t.Fatal(err)
	}
	run, err := PrepareRun([]Input{{Name: "run", Features: joined}}, Options{Version: OptionsVersion}, RunConfig{Redaction: &Redaction{Patterns: []string{`token-\d+`}}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := Render(run.Features, run.Options)
	if err != nil || strings.Contains(string(page), "token-12345") || !strings.Contains(string(page), "REDACTED") {
		t.Error("the earlier attempt was not redacted", err)
	}
}
