package role

import (
	"context"
	"strings"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

type recordingRemoteMailer struct {
	from, to, text string
	meta           core.MailMeta
}

func (r *recordingRemoteMailer) DeliverRemoteMail(from, to, text string, meta core.MailMeta) (int, error) {
	r.from, r.to, r.text, r.meta = from, to, text, meta
	return 1, nil
}

// The sender address is the host's (RemoteSelf); the payload's `to` is the
// remote address, and the message continues the activation's trace.
func TestRunRemoteMailDeliversFromHostAddress(t *testing.T) {
	obs := &fakeObserver{}
	rm := &recordingRemoteMailer{}
	rt := &Runtime{Observer: obs, RemoteMailer: rm, RemoteSelf: "svc@home", Trace: "t1", Hops: 1}
	out, err := runRemoteMail(context.Background(), &config.UserConfig{}, rt, "ask vps",
		[]byte(`{"to":"worker@vps","text":"check the gate"}`))
	if err != nil {
		t.Fatalf("runRemoteMail: %v", err)
	}
	if rm.from != "svc@home" || rm.to != "worker@vps" || rm.text != "check the gate" {
		t.Fatalf("delivered from %q to %q text %q", rm.from, rm.to, rm.text)
	}
	if rm.meta.Trace != "t1" || rm.meta.Hops != 2 {
		t.Fatalf("meta = %+v, want trace t1 at hop 2", rm.meta)
	}
	if len(obs.toolCalls) != 1 || obs.toolCalls[0].Name != "remote_mail" || obs.toolCalls[0].Target != "worker@vps" {
		t.Fatalf("tool call = %#v", obs.toolCalls)
	}
	if !strings.Contains(out, "FROM: svc@home") || !strings.Contains(out, "HOP: 2/6") {
		t.Fatalf("observation = %q", out)
	}
}

func TestRunRemoteMailValidates(t *testing.T) {
	for _, payload := range []string{`{"to":"worker@vps"}`, `{"text":"hi"}`, `{"to":" ","text":"hi"}`, `{`} {
		if _, err := runRemoteMail(context.Background(), &config.UserConfig{}, &Runtime{}, "", []byte(payload)); err == nil {
			t.Errorf("payload %s was accepted", payload)
		}
	}
	// No address book configured: the tool says so instead of failing the run.
	if out, err := runRemoteMail(context.Background(), &config.UserConfig{}, &Runtime{Observer: &fakeObserver{}}, "", []byte(`{"to":"w@vps","text":"hi"}`)); err != nil || !strings.Contains(out, "no remote address book") {
		t.Fatalf("nil mailer: %q %v", out, err)
	}
	// Mailer present but no host name: the sender cannot be signed.
	rt := &Runtime{Observer: &fakeObserver{}, RemoteMailer: &recordingRemoteMailer{}}
	if out, err := runRemoteMail(context.Background(), &config.UserConfig{}, rt, "", []byte(`{"to":"w@vps","text":"hi"}`)); err != nil || !strings.Contains(out, "peers.toml") {
		t.Fatalf("no host name: %q %v", out, err)
	}
}
