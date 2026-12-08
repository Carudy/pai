package chat

import (
	"strings"

	"github.com/Carudy/pai/internal/provider"
)

// ActionType is the action discriminator in every agent response. "tool" names
// its tool at the top level; the rest carry a plain string payload.
type ActionType string

// The canonical action set. Chat mode uses the first four; a service session
// adds the two capability-gated actions marked below. Response validation and
// the output guide both derive from an ActionSet, so a mode cannot advertise an
// action it would reject.
const (
	ActionTool      ActionType = "tool"
	ActionAsk       ActionType = "ask"
	ActionDone      ActionType = "done"
	ActionTerminate ActionType = "terminate"

	// ActionInform reports status, updates the status document, and ends the
	// activation. Service mode only.
	ActionInform ActionType = "inform"
	// ActionYield pauses until the next event. Service mode only.
	ActionYield ActionType = "yield"
)

// ActionSet is the ordered set of actions one mode allows. The order is the
// order in which the guide renders them.
type ActionSet []ActionType

// ChatActions is the interactive set. It is returned by value so a caller
// cannot mutate the canonical order.
func ChatActions() ActionSet {
	return ActionSet{ActionTool, ActionAsk, ActionDone, ActionTerminate}
}

// ServiceActions is the resident-session set: chat plus inform and yield.
func ServiceActions() ActionSet {
	return ActionSet{ActionTool, ActionAsk, ActionInform, ActionYield, ActionDone, ActionTerminate}
}

// Has reports whether the set allows a. The zero set means chat.
func (s ActionSet) Has(a ActionType) bool {
	for _, x := range s.orChat() {
		if x == a {
			return true
		}
	}
	return false
}

// Enum renders the set as "tool|ask|done|terminate". The zero set means chat.
func (s ActionSet) Enum() string {
	set := s.orChat()
	names := make([]string, len(set))
	for i, a := range set {
		names[i] = string(a)
	}
	return strings.Join(names, "|")
}

// orChat treats the zero value as chat, so a hand-built RolePrompt without an
// explicit action set keeps today's behaviour.
func (s ActionSet) orChat() ActionSet {
	if len(s) == 0 {
		return ChatActions()
	}
	return s
}

// knownActions is the parser's vocabulary. Parsing is syntactic: every action a
// mode could ever use is recognized, and capability is checked by ValidateFor.
var knownActions = []ActionType{
	ActionTool, ActionAsk, ActionInform, ActionYield, ActionDone, ActionTerminate,
}

func isKnownAction(a ActionType) bool {
	return ActionSet(knownActions).Has(a)
}

// ActionEnum renders the interactive action set. It is kept for callers that
// only care about the chat contract; new code uses ActionSet.Enum.
func ActionEnum() string {
	return ChatActions().Enum()
}

// responseSchema is the JSON Schema for one mode's reply envelope, for providers
// whose structured-output mode takes a schema. It constrains the shape that
// models get wrong — the action enum, the top-level toolname, and the required
// fields — while leaving payload unconstrained, because tool arguments are
// arbitrary JSON and prose payloads must remain free text.
func responseSchema(actions ActionSet) map[string]any {
	set := actions.orChat()
	names := make([]string, len(set))
	for i, action := range set {
		names[i] = string(action)
	}
	// A reply carries either a single payload or a batch of calls, never both, so
	// the schema requires one of the two rather than pinning "payload" required:
	// a batch reply has no payload of its own.
	return map[string]any{
		"type":                 "object",
		"additionalProperties": false,
		"required":             []string{"action", "reason"},
		"properties": map[string]any{
			"action":   map[string]any{"type": "string", "enum": names},
			"toolname": map[string]any{"type": "string"},
			"payload":  map[string]any{},
			"reason":   map[string]any{"type": "string"},
			"calls": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type":                 "object",
					"additionalProperties": false,
					// reason is required here, unlike the top-level optional one: a batch
					// is several targets, and the reply's reason cannot say which call is
					// which. Providers that ignore json_schema fall back to inheriting it.
					"required": []string{"toolname", "payload", "reason"},
					"properties": map[string]any{
						"toolname": map[string]any{"type": "string"},
						"payload":  map[string]any{},
						"reason":   map[string]any{"type": "string"},
					},
				},
			},
		},
		"anyOf": []any{
			map[string]any{"required": []string{"payload"}},
			map[string]any{"required": []string{"calls"}},
		},
	}
}

// OutputGuide is the system-owned output contract for chat mode.
func OutputGuide() string {
	return OutputGuideFor(ChatActions())
}

// OutputGuideFor renders the contract for the given action set. The head is
// frozen and prefix-cached, so its length is paid once per session; the
// per-turn nudge is OutputReminder.
func OutputGuideFor(actions ActionSet) string {
	set := actions.orChat()
	var b strings.Builder
	b.WriteString(`## Response format

Reply with exactly ONE JSON object and nothing else — no prose before or after
it, no markdown code fences. Every response has three fields:
  "action"  one of `)
	b.WriteString(set.Enum())
	b.WriteString(`
  "payload" the action's content (a tool batch carries "calls" instead)
  "reason"  a short explanation of why you chose this action

Concrete examples per action:

`)
	for i, action := range set {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(actionGuide(action))
	}
	b.WriteString("\n\nEvery { needs a matching }; never emit more than one object.")
	return b.String()
}

// actionGuide is one action's section. The chat sections must stay byte-stable:
// they are part of the prefix-cached head.
func actionGuide(action ActionType) string {
	switch action {
	case ActionTool:
		return `- tool — run a tool. For one call, "toolname" sits at the top level beside
  "payload" (a string or an object per that tool's schema, listed above). For
  several independent calls, use "calls": one object, one approval, run in order.
  Each call takes its own "reason" saying why that one is there. Use a batch only
  when the calls do not depend on each other's output; a call that needs what an
  earlier one printed belongs in a later reply. For example, execute takes a plain
  command, or an object naming the directory to run it in:
  ` + ToolExample() + `
  ` + ToolObjectExample() + `
  ` + ToolBatchExample()
	case ActionAsk:
		return `- ask — ask the user a question; payload is the question string.
  {"action":"ask","payload":"Which host should I deploy to?","reason":"the target host is unclear"}`
	case ActionInform:
		return `- inform — report status to the user; payload is the status text. This ends the
  current activation, and the session sleeps until the next event.
  {"action":"inform","payload":"River level 3.8 m, above the warning band.","reason":"crossed the warning threshold"}`
	case ActionYield:
		return `- yield — nothing more to do right now; sleep until the next event. An optional
  object payload may carry hints ("until", "on"); unknown hints are ignored.
  {"action":"yield","payload":{"until":"2026-10-22T12:05:00Z","on":["watch:river-level","mail"]},"reason":"next sample is due at :05"}`
	case ActionDone:
		return `- done — the task is finished; payload is a summary of what you accomplished, use markdown format if suitable.
  {"action":"done","payload":"Deployed v1.2 to staging; the health check returned 200.","reason":"task complete"}`
	case ActionTerminate:
		return `- terminate — the task cannot be completed; payload explains why.
  {"action":"terminate","payload":"No SSH access to the host and no credentials were provided.","reason":"cannot proceed"}`
	default:
		return ""
	}
}

// OutputReminder is the per-turn one-liner rendered after the conversation — the
// last thing the model reads before generating. The full contract lives in the
// head; this only jogs it, and stays short so it costs almost nothing per turn.
// "between its fields" is there because the common failure is not prose around
// the object but a sentence written inside it after the last member.
func OutputReminder() string {
	return `Remember: reply with exactly one valid JSON object — no prose before, after, or between its fields, and no code fences; escape line breaks inside strings as \n.`
}

// ToolExample is a literal tool response with a plain string payload — the common
// case — embedded in the guide so the shape is shown rather than described.
func ToolExample() string {
	return `{"action":"tool","toolname":"execute","payload":"df -h","reason":"check disk space"}`
}

// ToolObjectExample is a second literal tool response, showing the object payload
// shape: a command plus the directory it runs in. "An object when the schema says
// so" alone did not stop the model from encoding a directory as `cd <dir> && …`,
// so the exact nested shape is shown beside the string one.
func ToolObjectExample() string {
	return `{"action":"tool","toolname":"execute","payload":{"cmd":"ls -la","dir":"/var/log"},"reason":"inspect the nginx log dir"}`
}

// ToolBatchExample shows the batch form: several independent calls in one reply.
// They are one "tool" action with a "calls" array, not several objects, so the
// contract is still exactly one object. Calls run in order, so list them in the
// order you mean them; anything that depends on an earlier result belongs in a
// later reply, not in the same batch.
//
// Each call carries its own reason. The reply's reason explains why this is one
// batch; a call's reason explains why that command is in it, which is what a reader
// of the card or the audit log needs and what a parent reason cannot supply for a
// target it never names. An empty per-call reason is filled from the reply's, so the
// field is a chance to be specific here, not a formality — but the example shows it
// filled, because a model copies an example and reads prose.
func ToolBatchExample() string {
	return `{"action":"tool","reason":"read the three files that define the parser","calls":[
    {"toolname":"read","payload":"internal/chat/response.go","reason":"the protocol envelope"},
    {"toolname":"read","payload":"internal/chat/schema.go","reason":"what the provider is told to emit"},
    {"toolname":"read","payload":"internal/chat/prompt.go","reason":"how the guide is composed"}
  ]}`
}

// responseFormat picks the strongest shape the operator opted into. json_object
// is the default because every OpenAI-compatible provider understands it.
// json_schema constrains the envelope itself, which is what stops prose drifting
// into the object, but support is uneven (and some providers ignore JSON modes
// while streaming), so it is opt-in.
func responseFormat(actions ActionSet, schema bool) *provider.ResponseFormat {
	if !schema {
		return &provider.ResponseFormat{Type: "json_object"}
	}
	return &provider.ResponseFormat{
		Type:       "json_schema",
		JSONSchema: &provider.JSONSchemaSpec{Name: "pai_response", Schema: responseSchema(actions)},
	}
}
