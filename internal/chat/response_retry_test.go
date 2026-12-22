package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/provider"
)

func retryCfg() *config.UserConfig {
	return &config.UserConfig{DefaultModel: "test:model", Streaming: false, Context: config.ContextConfig{KeepTurns: 4}}
}

// lastUserMessage returns the newest user message a retry request carried — the
// correction the model is about to read.
func lastUserMessage(msgs []provider.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == provider.RoleUser {
			return msgs[i].Content
		}
	}
	return ""
}

// An empty reason is not a JSON error. The correction must say so in its own
// words, show a complete example, and a following valid reply must pass.
func TestRetryFeedbackNamesMissingReason(t *testing.T) {
	missing := `{"action":"done","payload":"ok","reason":""}`
	fp := &retryCompletionProvider{replies: []string{`{"action":"done","payload":"ok","reason":"task complete"}`}}
	obs := &recordingObserver{}
	resp, _, err := ParseResponseWithRetry(context.Background(), retryCfg(), &RolePrompt{}, Ports{Provider: fp, Observer: obs}, missing, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Reason != "task complete" {
		t.Fatalf("reason = %q", resp.Reason)
	}
	msg := lastUserMessage(fp.seen[0])
	for _, want := range []string{"reason", "was empty", `"action":"done"`, "Retry 2/3"} {
		if !strings.Contains(msg, want) {
			t.Errorf("correction missing %q:\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "not valid JSON") {
		t.Errorf("a valid object with an empty reason was called invalid JSON:\n%s", msg)
	}
	// The missing-reason branch has its own wrong/right example on the last attempt.
	lastMissing := formatRetryMessage(maxFormatRetries-2, ErrMissingReason, false, ReplyMeta{}, ChatActions())
	if !strings.Contains(lastMissing, "Wrong: {\"action\":\"done\"") || !strings.Contains(lastMissing, "Right: {") {
		t.Errorf("missing-reason final correction lacks worked examples:\n%s", lastMissing)
	}
}

// When the model never produces a reason, a reply that is otherwise valid is kept
// with a visible placeholder rather than ending the run with an error.
func TestMissingReasonSurvivesFinalAttemptWithPlaceholder(t *testing.T) {
	missing := `{"action":"done","payload":"ok","reason":"  "}`
	fp := &retryCompletionProvider{replies: []string{missing, missing}}
	obs := &recordingObserver{}
	resp, _, err := ParseResponseWithRetry(context.Background(), retryCfg(), &RolePrompt{}, Ports{Provider: fp, Observer: obs}, missing, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Action != ActionDone || resp.Reason != missingReasonPlaceholder {
		t.Fatalf("resp = %+v", resp)
	}
	if len(fp.seen) != 2 {
		t.Fatalf("retry requests = %d, want 2", len(fp.seen))
	}
	joined := strings.Join(obs.notices, "\n")
	if !strings.Contains(joined, "placeholder") {
		t.Fatalf("notices = %v", obs.notices)
	}
}

// The last retry is the last chance before the run fails, so its correction says
// so explicitly; earlier retries do not.
func TestRetryFeedbackEscalatesOnFinalAttempt(t *testing.T) {
	// Balanced braces but invalid syntax: not a truncation, so the syntax branch
	// (and its escalation) is what is under test.
	bad := `{"action": done}`
	fp := &retryCompletionProvider{replies: []string{bad, `{"action":"done","payload":"ok","reason":"task complete"}`}}
	obs := &recordingObserver{}
	resp, _, err := ParseResponseWithRetry(context.Background(), retryCfg(), &RolePrompt{}, Ports{Provider: fp, Observer: obs}, bad, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Reason != "task complete" {
		t.Fatalf("resp = %+v", resp)
	}
	first := lastUserMessage(fp.seen[0])
	last := lastUserMessage(fp.seen[1])
	if !strings.Contains(first, "Retry 2/3") || strings.Contains(first, "FINAL ATTEMPT") {
		t.Errorf("first correction:\n%s", first)
	}
	if !strings.Contains(last, "FINAL ATTEMPT (3/3)") {
		t.Errorf("last correction:\n%s", last)
	}
	if !strings.Contains(last, "not valid JSON") {
		t.Errorf("syntax failure not named:\n%s", last)
	}
	// The last correction adds a worked wrong/right example; the first does not.
	if !strings.Contains(last, "Wrong:") || !strings.Contains(last, "Right:") {
		t.Errorf("last correction lacks a worked example:\n%s", last)
	}
	if strings.Contains(first, "Wrong:") {
		t.Errorf("early correction should stay short:\n%s", first)
	}
}

// A syntax failure that never recovers still ends in the historical error.
func TestRetryExhaustedStillFails(t *testing.T) {
	fp := &retryCompletionProvider{replies: []string{"not json", "also not json"}}
	_, _, err := ParseResponseWithRetry(context.Background(), retryCfg(), &RolePrompt{}, Ports{Provider: fp, Observer: &recordingObserver{}}, "not json", nil)
	if err == nil || !strings.Contains(err.Error(), "after 3 attempts") {
		t.Fatalf("err = %v", err)
	}
}
