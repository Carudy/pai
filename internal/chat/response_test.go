package chat

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseToolAction(t *testing.T) {
	resp, err := ParseResponse(`{"action":"tool","toolname":"execute","payload":"df -h","reason":"check disk"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := resp.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if resp.Action != ActionTool {
		t.Errorf("action = %q", resp.Action)
	}
	if resp.ToolName != "execute" {
		t.Errorf("toolname = %q", resp.ToolName)
	}
	if resp.Reason != "check disk" {
		t.Errorf("reason = %q", resp.Reason)
	}

	var args string
	if err := json.Unmarshal(resp.Payload, &args); err != nil || args != "df -h" {
		t.Errorf("payload = %s (err %v)", resp.Payload, err)
	}
}

// A tool whose arguments are an object (remote) is unchanged: the object is the
// payload, and the tool name is now beside it rather than around it.
func TestParseToolActionObjectArguments(t *testing.T) {
	resp, err := ParseResponse(`{"action":"tool","toolname":"remote","payload":{"host":"nb","cmd":"ls"},"reason":"r"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := resp.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if resp.ToolName != "remote" {
		t.Errorf("toolname = %q", resp.ToolName)
	}
	if !strings.Contains(string(resp.Payload), `"host"`) || !strings.Contains(string(resp.Payload), `"cmd"`) {
		t.Errorf("payload = %s, want the tool's arguments", resp.Payload)
	}
}

// The old nested shape is now invalid — it must not silently pass as a tool
// action with no tool name.
func TestValidateRejectsNestedToolShape(t *testing.T) {
	resp, err := ParseResponse(`{"action":"tool","payload":{"toolname":"execute","payload":"df -h"},"reason":"r"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := resp.Validate(); err == nil {
		t.Error("expected the nested tool shape to be rejected")
	}
}

func TestValidate(t *testing.T) {
	valid := []string{
		`{"action":"ask","payload":"which host?","reason":"r"}`,
		`{"action":"done","payload":"finished","reason":"r"}`,
		`{"action":"terminate","payload":"cannot proceed","reason":"r"}`,
		`{"action":"tool","toolname":"execute","payload":"ls","reason":"r"}`,
		ToolExample(),
		ToolObjectExample(),
	}
	for _, raw := range valid {
		resp, err := ParseResponse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if err := resp.Validate(); err != nil {
			t.Errorf("validate %s: %v", raw, err)
		}
	}

	invalid := map[string]string{
		"unknown action":    `{"action":"frobnicate","payload":"x","reason":"r"}`,
		"missing action":    `{"payload":"x","reason":"r"}`,
		"empty payload":     `{"action":"done","payload":"","reason":"r"}`,
		"tool without name": `{"action":"tool","payload":"df -h","reason":"r"}`,
	}
	for name, raw := range invalid {
		resp, err := ParseResponse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if err := resp.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
}

// The examples shown to the model have to be valid responses themselves.
func TestGuideExampleIsValid(t *testing.T) {
	for _, example := range []string{ToolExample(), ToolObjectExample()} {
		resp, err := ParseResponse(example)
		if err != nil {
			t.Fatalf("parse example %s: %v", example, err)
		}
		if err := resp.Validate(); err != nil {
			t.Fatalf("the guide's own example does not validate (%s): %v", example, err)
		}
		if !strings.Contains(OutputGuide(), example) {
			t.Errorf("the guide should show %s verbatim", example)
		}
	}
}

// A model often writes a literal newline or tab inside a prose payload. That is
// invalid JSON, but the intent is unambiguous; escape it instead of losing the
// answer and spending a retry.
func TestParseRepairsRawControlCharsInStrings(t *testing.T) {
	raw := "{\"action\":\"ask\",\"payload\":\"line one\nline two\tend\",\"reason\":\"r\"}"
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Action != ActionAsk || resp.GetPayload() != "line one\nline two\tend" {
		t.Fatalf("action=%q payload=%q", resp.Action, resp.GetPayload())
	}
}

// The repair is limited to string literals; structural whitespace outside a
// string must not be rewritten.
func TestRepairJSONControlsOnlyInsideStrings(t *testing.T) {
	fixed, changed := repairJSONControls("{\n  \"a\": \"x\ny\"\n}")
	if !changed || !strings.Contains(fixed, `"a": "x\ny"`) {
		t.Fatalf("fixed = %q changed=%v", fixed, changed)
	}
	if !strings.Contains(fixed, "{\n  ") || !strings.Contains(fixed, "\n}") {
		t.Fatalf("structural whitespace changed: %q", fixed)
	}
}

// A response with a missing closing brace (a model miscounting nesting) must be
// reported as unparseable rather than half-applied.
func TestParseUnbalancedIsError(t *testing.T) {
	raw := `{"action":"tool","toolname":"remote","payload":{"host":"h","cmd":"ls"},"reason":"r"`
	_, err := ParseResponse(raw)
	if err == nil {
		t.Fatal("expected a parse error for unbalanced JSON")
	}
	// The message should point at truncation rather than a cryptic decoder error.
	if !strings.Contains(err.Error(), "truncated") {
		t.Errorf("error = %v, want it to mention truncation", err)
	}
}

// Prose and stray braces around the object are tolerated.
func TestParseSurroundedByProse(t *testing.T) {
	raw := "Sure, here you go:\n\n```json\n{\"action\":\"done\",\"payload\":\"all set\",\"reason\":\"r\"}\n```\n\nLet me know if you need {anything} else."
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Action != ActionDone || resp.GetPayload() != "all set" {
		t.Errorf("got action=%q payload=%q", resp.Action, resp.GetPayload())
	}
}

// A brace inside a string value must not shift the object boundary.
func TestParseBraceInsideString(t *testing.T) {
	raw := `{"action":"done","payload":"use {} for maps, and {a} for sets","reason":"r"}`
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.GetPayload() != "use {} for maps, and {a} for sets" {
		t.Errorf("payload = %q", resp.GetPayload())
	}
}

// Two objects back-to-back: the decoder must not concatenate them (the old
// first-{-to-last-} span did, producing invalid JSON).
func TestParsePicksFirstOfTwoObjects(t *testing.T) {
	raw := `{"action":"done","payload":"first","reason":"r"} {"action":"done","payload":"second","reason":"r"}`
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.GetPayload() != "first" {
		t.Errorf("payload = %q, want the first object", resp.GetPayload())
	}
}

// A non-response JSON object in the prose must not shadow the real response.
func TestParseSkipsUnrecognizedObject(t *testing.T) {
	raw := `The config looks like {"temperature":0.5} but here is my answer: {"action":"done","payload":"ok","reason":"r"}`
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Action != ActionDone || resp.GetPayload() != "ok" {
		t.Errorf("got action=%q payload=%q; the unrecognized object won", resp.Action, resp.GetPayload())
	}
}

// A lone object with no recognized action still parses, so Validate (not Parse)
// reports the field-level problem and the retry loop can correct it.
func TestParseNoActionDefersToValidate(t *testing.T) {
	resp, err := ParseResponse(`{"payload":"x","reason":"r"}`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := resp.Validate(); err == nil {
		t.Error("expected Validate to reject a missing action")
	}
}

func TestJSONCandidates(t *testing.T) {
	got := jsonCandidates(`a {x} b {"n":1} c`)
	want := []string{`{x}`, `{"n":1}`}
	if len(got) != len(want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidate %d = %q, want %q", i, got[i], want[i])
		}
	}

	// A prose brace with no closing brace must not hide the real object.
	got = jsonCandidates(`a { b {"n":1}`)
	if len(got) != 1 || got[0] != `{"n":1}` {
		t.Fatalf("prose brace: got %q", got)
	}
}

// A stray unmatched brace in prose must not hide the real object behind it.
func TestParseContinuesAfterUnmatchedProseBrace(t *testing.T) {
	raw := "I'll write it as { and then:\n{\"action\":\"done\",\"payload\":\"ok\",\"reason\":\"r\"}"
	resp, err := ParseResponse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if resp.Action != ActionDone || resp.GetPayload() != "ok" {
		t.Fatalf("got action=%q payload=%q", resp.Action, resp.GetPayload())
	}
}

// A genuinely truncated response is still reported through the sentinel, so the
// retry loop can ask for a shorter response instead of a generic correction.
func TestTruncatedResponseSentinel(t *testing.T) {
	raw := `{"action":"tool","toolname":"remote","payload":{"host":"h","cmd":"ls"},"reason":"r"`
	_, err := ParseResponse(raw)
	if !errors.Is(err, ErrTruncatedResponse) {
		t.Fatalf("err = %v, want ErrTruncatedResponse", err)
	}
}

// A model writing Chinese sometimes continues in prose inside the object after a
// complete pair, or uses full-width punctuation between members. Both are model
// mistakes; the parser recovers them without spending a retry, and never rewrites
// Chinese text inside a string.
func TestParseResponseRepairsModelJSONMistakes(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		payload string
		repair  string
	}{
		{
			name:    "han prose after a pair",
			raw:     `{"action":"done","payload":"已完成","reason":"完成"已处理}`,
			payload: "已完成",
			repair:  "cut prose written inside the object",
		},
		{
			name:    "prose on its own line",
			raw:     "{\"action\":\"done\",\"payload\":\"已写入\",\"reason\":\"完成\"\n\n已完成写入}",
			payload: "已写入",
			repair:  "cut prose written inside the object",
		},
		{
			name:    "missing comma",
			raw:     `{"action":"done","payload":"已完成" "reason":"完成"}`,
			payload: "已完成",
			repair:  "cut prose written inside the object",
		},
		{
			name:    "trailing comma",
			raw:     `{"action":"done","payload":"已完成",}`,
			payload: "已完成",
			repair:  "cut prose written inside the object",
		},
		{
			name:    "full-width punctuation",
			raw:     "{\"action\"：\"done\"，\"payload\"：\"已完成\"，\"reason\"：\"完成\"}",
			payload: "已完成",
			repair:  "normalized full-width punctuation",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, repair, err := parseResponse(tc.raw)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if err := resp.Validate(); err != nil {
				t.Fatalf("validate: %v", err)
			}
			if resp.Action != ActionDone || resp.GetPayload() != tc.payload {
				t.Fatalf("response = %+v payload=%q", resp, resp.GetPayload())
			}
			if repair != tc.repair {
				t.Fatalf("repair = %q, want %q", repair, tc.repair)
			}
		})
	}
}

func TestParseResponseKeepsChinesePunctuationInsideStrings(t *testing.T) {
	raw := `{"action":"done","payload":"已完成，但需检查：水位","reason":"中文标点"}`
	resp, repair, err := parseResponse(raw)
	if err != nil || repair != "" {
		t.Fatalf("parse = %q, %v", repair, err)
	}
	if got := resp.GetPayload(); got != "已完成，但需检查：水位" {
		t.Fatalf("payload = %q, full-width punctuation inside a string was rewritten", got)
	}
}

// A response that is genuinely cut off is not salvageable: cutting it further
// would accept a truncated payload. It must keep the existing retry path.
func TestParseResponseDoesNotSalvageTruncated(t *testing.T) {
	if _, err := ParseResponse(`{"action":"tool","payload":"df`); !errors.Is(err, ErrTruncatedResponse) {
		t.Fatalf("err = %v, want ErrTruncatedResponse", err)
	}
}

// A batch is one object with a calls array: the contract stays "exactly one JSON
// object", and the batch is one decision to act rather than several.
func TestParseResponseBatch(t *testing.T) {
	resp, err := ParseResponse(`{"action":"tool","reason":"read both","calls":[
		{"toolname":"read","payload":"a.go"},
		{"toolname":"read","payload":{"path":"b.go","limit":10}}]}`)
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	if err := resp.Validate(); err != nil {
		t.Fatalf("a batch should validate: %v", err)
	}
	calls := resp.ToolCalls()
	if len(calls) != 2 || calls[0].ToolName != "read" || calls[1].ToolName != "read" {
		t.Fatalf("calls = %+v", calls)
	}
	// The first has no reason of its own, so the reply's reason is the batch's.
	if resp.Reason != "read both" {
		t.Errorf("reason = %q", resp.Reason)
	}
}

// A single call keeps its own shape, and mixing the two forms is refused: a reply
// that names a tool and a batch at once has no unambiguous meaning.
func TestToolCallShapesAreExclusive(t *testing.T) {
	single, err := ParseResponse(`{"action":"tool","toolname":"execute","payload":"ls","reason":"look"}`)
	if err != nil {
		t.Fatal(err)
	}
	if calls := single.ToolCalls(); len(calls) != 1 || calls[0].ToolName != "execute" {
		t.Fatalf("single calls = %+v", calls)
	}

	both, err := ParseResponse(`{"action":"tool","toolname":"execute","payload":"ls","calls":[{"toolname":"read","payload":"a"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := both.Validate(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("mixing forms = %v", err)
	}

	// A call without a name or a payload is refused with the index, so the model
	// can fix the right entry.
	nameless, err := ParseResponse(`{"action":"tool","calls":[{"toolname":"read","payload":"a"},{"payload":"b"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := nameless.Validate(); err == nil || !strings.Contains(err.Error(), "calls[1]") {
		t.Fatalf("nameless call = %v", err)
	}
}

// The batch ceiling is the operator's, not the model's, so it is a separate check
// and its message names the setting.
func TestValidateLimitForCapsTheBatch(t *testing.T) {
	resp, err := ParseResponse(`{"action":"tool","calls":[
		{"toolname":"read","payload":"a"},{"toolname":"read","payload":"b"},{"toolname":"read","payload":"c"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.ValidateLimitFor(ChatActions(), 3); err != nil {
		t.Fatalf("three calls at the limit should pass: %v", err)
	}
	err = resp.ValidateLimitFor(ChatActions(), 2)
	if err == nil || !strings.Contains(err.Error(), "max_tool_calls") {
		t.Fatalf("over the limit = %v", err)
	}
}

// A batched call with no reason of its own inherits the reply's, so the terminal and
// the web card never show an empty reason line. One session's transcript had 80 of
// 149 batched calls without a per-call reason, which rendered as a bare `[TOOL 💬]`.
func TestToolCallsInheritTheReplyReason(t *testing.T) {
	raw := `{"action":"tool","reason":"read both files","calls":[
		{"toolname":"read","payload":"a.go"},
		{"toolname":"read","payload":"b.go","reason":"and this one"}
	]}`
	var r Response
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	calls := r.ToolCalls()
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(calls))
	}
	if calls[0].Reason != "read both files" {
		t.Errorf("an empty reason should inherit the reply's, got %q", calls[0].Reason)
	}
	if calls[1].Reason != "and this one" {
		t.Errorf("an explicit reason must be kept, got %q", calls[1].Reason)
	}

	// A single call keeps working, including one with no reason at all.
	single := Response{Action: ActionTool, ToolName: "read", Payload: json.RawMessage(`"a.go"`)}
	if got := single.ToolCalls(); len(got) != 1 || got[0].ToolName != "read" {
		t.Fatalf("single call = %+v", got)
	}
}
