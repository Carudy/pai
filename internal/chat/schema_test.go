package chat

import (
	"strings"
	"testing"
)

// chatGuide is the exact contract shipped before action sets were introduced.
// The head is prefix-cached, so this byte sequence must not drift.
const chatGuide = `## Response format

Reply with exactly ONE JSON object and nothing else — no prose before or after
it, no markdown code fences. Every response has three fields:
  "action"  one of tool|ask|done|terminate
  "payload" the action's content (a tool batch carries "calls" instead)
  "reason"  a short explanation of why you chose this action

Concrete examples per action:

- tool — run a tool. For one call, "toolname" sits at the top level beside
  "payload" (a string or an object per that tool's schema, listed above). For
  several independent calls, use "calls": one object, one approval, run in order.
  Each call takes its own "reason" saying why that one is there. Use a batch only
  when the calls do not depend on each other's output; a call that needs what an
  earlier one printed belongs in a later reply. For example, execute takes a plain
  command, or an object naming the directory to run it in:
  {"action":"tool","toolname":"execute","payload":"df -h","reason":"check disk space"}
  {"action":"tool","toolname":"execute","payload":{"cmd":"ls -la","dir":"/var/log"},"reason":"inspect the nginx log dir"}
  {"action":"tool","reason":"read the three files that define the parser","calls":[
    {"toolname":"read","payload":"internal/chat/response.go","reason":"the protocol envelope"},
    {"toolname":"read","payload":"internal/chat/schema.go","reason":"what the provider is told to emit"},
    {"toolname":"read","payload":"internal/chat/prompt.go","reason":"how the guide is composed"}
  ]}

- ask — ask the user a question; payload is the question string.
  {"action":"ask","payload":"Which host should I deploy to?","reason":"the target host is unclear"}

- done — the task is finished; payload is a summary of what you accomplished, use markdown format if suitable.
  {"action":"done","payload":"Deployed v1.2 to staging; the health check returned 200.","reason":"task complete"}

- terminate — the task cannot be completed; payload explains why.
  {"action":"terminate","payload":"No SSH access to the host and no credentials were provided.","reason":"cannot proceed"}

Every { needs a matching }; never emit more than one object.`

func TestChatGuideIsByteStable(t *testing.T) {
	if got := OutputGuide(); got != chatGuide {
		t.Fatalf("chat guide changed:\n--- got ---\n%s\n--- want ---\n%s", got, chatGuide)
	}
}

func TestServiceGuideAdvertisesServiceActions(t *testing.T) {
	guide := OutputGuideFor(ServiceActions())
	for _, want := range []string{
		`"action"  one of tool|ask|inform|yield|done|terminate`,
		`{"action":"inform"`,
		`{"action":"yield"`,
		`{"action":"done"`,
	} {
		if !strings.Contains(guide, want) {
			t.Errorf("service guide is missing %q", want)
		}
	}
}

func TestServiceActionsValidateOnlyInServiceMode(t *testing.T) {
	for _, raw := range []string{
		`{"action":"inform","payload":"level 3.8 m","reason":"crossed the band"}`,
		`{"action":"yield","payload":{"until":"2026-10-22T12:05:00Z"},"reason":"next sample"}`,
	} {
		resp, err := ParseResponse(raw)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if err := resp.ValidateFor(ServiceActions()); err != nil {
			t.Errorf("service mode rejected %s: %v", raw, err)
		}
		if err := resp.ValidateFor(ChatActions()); err == nil {
			t.Errorf("chat mode accepted %s", raw)
		}
	}
}

func TestActionSetOrderAndEnum(t *testing.T) {
	if got := ChatActions().Enum(); got != "tool|ask|done|terminate" {
		t.Errorf("chat enum = %q", got)
	}
	if got := ServiceActions().Enum(); got != "tool|ask|inform|yield|done|terminate" {
		t.Errorf("service enum = %q", got)
	}
	if !ServiceActions().Has(ActionYield) || ChatActions().Has(ActionYield) {
		t.Error("action set membership is wrong")
	}
	if !ActionSet(nil).Has(ActionDone) {
		t.Error("the zero action set should mean chat")
	}
}

// Structured output is opt-in: the schema constrains the envelope and leaves the
// payload free, and the action enum follows the mode (services allow inform/yield).
func TestResponseFormatSchema(t *testing.T) {
	plain := responseFormat(ChatActions(), false)
	if plain.Type != "json_object" || plain.JSONSchema != nil {
		t.Fatalf("default format = %+v", plain)
	}

	strict := responseFormat(ServiceActions(), true)
	if strict.Type != "json_schema" || strict.JSONSchema == nil || strict.JSONSchema.Name != "pai_response" {
		t.Fatalf("schema format = %+v", strict)
	}
	schema := strict.JSONSchema.Schema.(map[string]any)
	props := schema["properties"].(map[string]any)
	actions := props["action"].(map[string]any)["enum"].([]string)
	if strings.Join(actions, "|") != "tool|ask|inform|yield|done|terminate" {
		t.Fatalf("action enum = %v", actions)
	}
	required := schema["required"].([]string)
	// Payload is no longer unconditionally required: a tool batch carries "calls"
	// instead, and the anyOf expresses that choice without letting a reply omit
	// both.
	if strings.Join(required, ",") != "action,reason" {
		t.Fatalf("required = %v", required)
	}
	anyOf, ok := schema["anyOf"].([]any)
	if !ok || len(anyOf) != 2 {
		t.Fatalf("anyOf should offer payload-or-calls, got %v", schema["anyOf"])
	}
	calls, ok := props["calls"].(map[string]any)
	if !ok || calls["type"] != "array" {
		t.Fatalf("calls = %v", props["calls"])
	}
	item := calls["items"].(map[string]any)
	// A call must also say why it is in the batch. The reply's reason covers the
	// decision to act; only the call's own reason can tell three reads apart, and a
	// provider that honours this schema is the one place the field can be enforced.
	if strings.Join(item["required"].([]string), ",") != "toolname,payload,reason" {
		t.Fatalf("a call must name a tool, a payload, and a reason: %v", item["required"])
	}
	if len(props["payload"].(map[string]any)) != 0 {
		t.Fatal("payload schema must stay unconstrained for arbitrary tool arguments")
	}
	if strict.JSONSchema.Strict {
		t.Fatal("strict mode cannot express arbitrary payloads and must stay off")
	}
}
