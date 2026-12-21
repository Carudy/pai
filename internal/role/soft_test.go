package role

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Carudy/pai/internal/chat"
	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/provider"
)

func TestIsSoftError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"cancelled", context.Canceled, false},
		{"invalid reply", fmt.Errorf("x: %w", chat.ErrModelReplyInvalid), true},
		{"missing reason", chat.ErrMissingReason, true},
		{"stalled", provider.ErrStalled, true},
		{"http 429", &provider.HTTPError{Status: 429}, true},
		{"http 503", &provider.HTTPError{Status: 503}, true},
		{"http 401", &provider.HTTPError{Status: 401}, false},
		{"eof", io.EOF, true},
		{"deadline", context.DeadlineExceeded, true},
		{"net", &net.OpError{Op: "dial", Err: errors.New("refused")}, true},
		{"other", errors.New("unknown role"), false},
	}
	for _, c := range cases {
		if got := isSoftError(c.err); got != c.want {
			t.Errorf("%s: isSoftError = %v, want %v", c.name, got, c.want)
		}
	}
}

// errProvider fails the first Completion with a soft transport error, then
// answers normally, to model a flaky provider inside one service run.
type errProvider struct {
	fail  error
	calls int
	reply string
}

func (p *errProvider) Completion(context.Context, provider.CompletionParams) (*provider.ChatCompletion, error) {
	p.calls++
	if p.calls == 1 {
		return nil, p.fail
	}
	return &provider.ChatCompletion{Choices: []provider.Choice{{
		Message:      provider.Message{Role: provider.RoleAssistant, Content: p.reply},
		FinishReason: "stop",
	}}}, nil
}

func (p *errProvider) CompletionStream(context.Context, provider.CompletionParams) (<-chan provider.ChatCompletionChunk, <-chan error) {
	panic("streaming is disabled in this test")
}

// A soft model failure must not end the service: the activation is reported as
// a soft error, the host defers the retry, and the loop waits for the next wake.
func TestRunServiceContinuesAfterSoftFailure(t *testing.T) {
	rp, err := chat.LoadRolePromptForSession("devops", "", nil, nil, "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	fp := &errProvider{fail: &provider.HTTPError{Provider: "x", Status: 503}, reply: `{"action":"done","payload":"ok","reason":"done"}`}
	inbox := &fakeInbox{wakes: []core.Wake{
		{Situation: "first", Reason: "timer"},
		{Situation: "second", Reason: "retry"},
	}}
	cfg := &config.UserConfig{
		DefaultRole:  "devops",
		DefaultModel: "test:model",
		Context:      config.ContextConfig{KeepTurns: 4, ExecLimit: 8000, HeadLines: 80, TailLines: 40},
	}
	rt := &Runtime{Observer: &fakeObserver{}, Logger: nopLogger{}, Provider: fp}

	if err := RunService(context.Background(), cfg, rt, rp, inbox, nil); err != nil {
		t.Fatalf("RunService: %v", err)
	}
	if len(inbox.results) != 2 {
		t.Fatalf("acks = %d, want 2", len(inbox.results))
	}
	if inbox.results[0].Err == nil || !inbox.results[0].Soft {
		t.Fatalf("first ack = %+v, want a soft error", inbox.results[0])
	}
	if inbox.results[1].Err != nil || inbox.results[1].Outcome != "done" {
		t.Fatalf("second ack = %+v, want done", inbox.results[1])
	}
}
