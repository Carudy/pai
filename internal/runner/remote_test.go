package runner

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
)

func TestParseRemoteAddress(t *testing.T) {
	for _, tc := range []struct {
		in, session, host string
		wantErr           bool
	}{
		{"svc@vps", "svc", "vps", false},
		{"a-b@host-1", "a-b", "host-1", false},
		{"@vps", "", "", true},
		{"svc@", "", "", true},
		{"svc", "", "", true},
		{"", "", "", true},
	} {
		s, h, err := ParseRemoteAddress(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("%q: err = %v, wantErr %v", tc.in, err, tc.wantErr)
			continue
		}
		if !tc.wantErr && (s != tc.session || h != tc.host) {
			t.Errorf("%q: got (%q, %q), want (%q, %q)", tc.in, s, h, tc.session, tc.host)
		}
	}
}

// A remote message goes only to a resident session that opened its inbox; the
// limits (size, hops, rate) and the EventPeer shape match local mail.
func TestInboundRemoteMailRequiresOpenResidentInbox(t *testing.T) {
	m, backend := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})

	// Unknown target: refused.
	if _, err := m.InboundRemoteMail("svc@vps", "nobody", "hi", core.MailMeta{}); !errors.Is(err, ErrRemoteNoTarget) {
		t.Fatalf("unknown target = %v, want ErrRemoteNoTarget", err)
	}
	// Resident but inbox closed: refused as closed.
	if _, err := m.InboundRemoteMail("svc@vps", "svc", "hi", core.MailMeta{}); !errors.Is(err, ErrRemoteClosed) {
		t.Fatalf("closed inbox = %v, want ErrRemoteClosed", err)
	}
	// Open the inbox and deliver.
	if err := m.SetAcceptsMail("svc", true); err != nil {
		t.Fatalf("SetAcceptsMail: %v", err)
	}
	n, err := m.InboundRemoteMail("svc@vps", "svc", "ping from vps", core.MailMeta{Trace: "t-1", Hops: 1})
	if err != nil || n != 1 {
		t.Fatalf("deliver = (%d, %v), want (1, nil)", n, err)
	}
	backend.mu.Lock()
	var got []core.Event
	for _, ev := range backend.events {
		if ev.Kind == "remote_mail" {
			got = append(got, ev)
		}
	}
	backend.mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("remote_mail events = %d, want 1", len(got))
	}
	ev := got[0]
	if ev.Class != core.EventPeer || ev.Source != "remote:svc@vps" || ev.Payload != "ping from vps" || ev.Session != "sid-w" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.DedupKey == "" {
		t.Fatal("remote mail event has no dedup key, so a retried delivery would duplicate")
	}
	// A retried delivery of the same message shares the dedup key; a different
	// body, hop, or sender does not.
	if _, err := m.InboundRemoteMail("svc@vps", "svc", "ping from vps", core.MailMeta{Trace: "t-1", Hops: 1}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if _, err := m.InboundRemoteMail("svc@vps", "svc", "other body", core.MailMeta{Trace: "t-1", Hops: 1}); err != nil {
		t.Fatalf("other body: %v", err)
	}
	if _, err := m.InboundRemoteMail("svc@vps", "svc", "ping from vps", core.MailMeta{Trace: "t-1", Hops: 2}); err != nil {
		t.Fatalf("other hop: %v", err)
	}
	backend.mu.Lock()
	var keys []string
	for _, e := range backend.events {
		if e.Kind == "remote_mail" {
			keys = append(keys, e.DedupKey)
		}
	}
	backend.mu.Unlock()
	// The test backend does not coalesce, so each queued event carries a key; the
	// retry's key equals the first's, while the other body and other hop differ.
	if len(keys) != 4 || keys[0] != keys[1] || keys[0] == keys[2] || keys[0] == keys[3] {
		t.Fatalf("dedup keys = %v, want first==retry, others distinct", keys)
	}
	if ev.Trace != "t-1" || ev.Hops != 1 {
		t.Fatalf("provenance = trace %q hops %d, want t-1/1", ev.Trace, ev.Hops)
	}

	// Malformed sender, empty text, oversize, and hop overflow are refused.
	for _, tc := range []struct {
		name, from, text string
		hops             int
	}{
		{"bad sender", "no-at-sign", "x", 1},
		{"empty text", "svc@vps", "   ", 1},
		{"too big", "svc@vps", strings.Repeat("x", maxMailBytes+1), 1},
		{"hop overflow", "svc@vps", "x", core.MaxMailHops + 1},
	} {
		if _, err := m.InboundRemoteMail(tc.from, "svc", tc.text, core.MailMeta{Hops: tc.hops}); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
}

// Only a resident session can open its inbox; a chat session cannot receive a
// durable event at all.
func TestSetAcceptsMailRequiresResidentSession(t *testing.T) {
	m := New(context.Background(), &fakeBackend{}, 1)
	defer m.Close()
	if err := m.SetAcceptsMail("one", true); err == nil {
		t.Fatal("chat session accepted remote mail")
	}
	if err := m.SetAcceptsMail("ghost", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session = %v, want ErrNotFound", err)
	}
}

// A same-host remote address is delivered without a network hop; a remote one
// POSTs /api/mailbox on the peer's URL with the peer token.
func TestDeliverRemoteMailLocalAndPeer(t *testing.T) {
	m, _ := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	if err := m.SetAcceptsMail("svc", true); err != nil {
		t.Fatal(err)
	}

	var (
		mu      sync.Mutex
		got     map[string]any
		authHdr string
		status  = 200
	)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/mailbox" {
			t.Errorf("path = %q", r.URL.Path)
		}
		mu.Lock()
		authHdr = r.Header.Get("Authorization")
		defer mu.Unlock()
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer peer.Close()

	book := &config.Peers{Host: "home", Peers: map[string]config.Peer{
		"vps":  {URL: peer.URL, Token: "tok-vps"},
		"home": {URL: "http://unused", Token: ""},
	}}
	m.SetPeers(book)
	// A host the session did not select is refused even though peers.toml knows it.
	if _, err := m.DeliverRemoteMail("svc@home", "worker@vps", "x", core.MailMeta{Hops: 1}); err == nil || !strings.Contains(err.Error(), "has not selected") {
		t.Errorf("unselected peer err = %v", err)
	}
	if err := m.SetRemotePeers("svc", []string{"vps"}); err != nil {
		t.Fatalf("SetRemotePeers: %v", err)
	}

	// Own host name delivers in-process (no HTTP).
	n, err := m.DeliverRemoteMail("svc@home", "svc@home", "loop back", core.MailMeta{Hops: 1})
	if err != nil || n != 1 {
		t.Fatalf("local = (%d, %v)", n, err)
	}

	// Remote host POSTs to the peer.
	n, err = m.DeliverRemoteMail("svc@home", "worker@vps", "hello peer", core.MailMeta{Trace: "t-9", Hops: 2})
	if err != nil || n != 1 {
		t.Fatalf("peer = (%d, %v), want (1, nil)", n, err)
	}
	mu.Lock()
	if authHdr != "Bearer tok-vps" {
		t.Errorf("Authorization = %q, want Bearer tok-vps", authHdr)
	}
	if got["from"] != "svc@home" || got["to"] != "worker" || got["text"] != "hello peer" {
		t.Errorf("posted body = %v", got)
	}
	if got["trace"] != "t-9" || got["hops"] != float64(2) {
		t.Errorf("provenance = %v", got)
	}
	mu.Unlock()

	// Unknown host is refused before any network call.
	if _, err := m.DeliverRemoteMail("svc@home", "worker@nowhere", "x", core.MailMeta{Hops: 1}); err == nil || !strings.Contains(err.Error(), "unknown remote host") {
		t.Errorf("unknown host err = %v", err)
	}

	// A non-2xx answer is reported with the peer's status.
	mu.Lock()
	status = 403
	mu.Unlock()
	if _, err := m.DeliverRemoteMail("svc@home", "worker@vps", "x", core.MailMeta{Hops: 1}); err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("refusal err = %v", err)
	}
}

// The per-session peer selection is validated against peers.toml and persisted;
// selection drives the prompt head hosts and outbound gating.
func TestSetRemotePeersValidates(t *testing.T) {
	m, _ := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	m.SetPeers(&config.Peers{Host: "home", Peers: map[string]config.Peer{
		"vps": {URL: "http://vps.invalid"},
	}})
	if err := m.SetRemotePeers("svc", []string{"nowhere"}); err == nil || !strings.Contains(err.Error(), "unknown peer host") {
		t.Fatalf("unknown peer err = %v", err)
	}
	if err := m.SetRemotePeers("ghost", []string{"vps"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown session err = %v, want ErrNotFound", err)
	}
	if err := m.SetRemotePeers("svc", []string{"vps"}); err != nil {
		t.Fatalf("valid selection: %v", err)
	}
	if got := m.RemotePeerSelection("svc"); len(got) != 1 || got[0] != "vps" {
		t.Fatalf("selection = %v, want [vps]", got)
	}
	// Clearing turns remote mail off for the session.
	if err := m.SetRemotePeers("svc", nil); err != nil {
		t.Fatal(err)
	}
	if got := m.RemotePeerSelection("svc"); len(got) != 0 {
		t.Fatalf("selection after clear = %v, want empty", got)
	}
}

// A stopped session keeps the message until it starts, like local mail.
func TestInboundRemoteMailStoppedTargetKeepsEvent(t *testing.T) {
	m, backend := newWatchService(t, &serviceTestProvider{done: make(chan int, 1)})
	if err := m.SetAcceptsMail("svc", true); err != nil {
		t.Fatal(err)
	}
	if err := m.StopService("svc"); err != nil {
		t.Fatal(err)
	}
	n, err := m.InboundRemoteMail("svc@vps", "svc", "later", core.MailMeta{Hops: 1})
	if err != nil || n != 1 {
		t.Fatalf("deliver to stopped = (%d, %v), want (1, nil)", n, err)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	found := false
	for _, ev := range backend.events {
		if ev.Kind == "remote_mail" {
			found = true
		}
	}
	if !found {
		t.Fatal("the event was not queued for the stopped session")
	}
}
