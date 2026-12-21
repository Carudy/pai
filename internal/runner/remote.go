package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/core"
	"github.com/Carudy/pai/internal/netproxy"
	"github.com/Carudy/pai/internal/role"
)

// remoteMailTimeout bounds one outbound mailbox POST. Mail is a small, durable
// message: a peer that does not answer quickly is reported, not waited on.
const remoteMailTimeout = 15 * time.Second

// Sentinel errors for the inbound mailbox so the HTTP layer can map them to
// status codes without parsing text.
var (
	ErrRemoteNoTarget = errors.New("no such resident session on this host")
	ErrRemoteClosed   = errors.New("session does not accept remote mail")
	ErrRemoteTooBusy  = errors.New("mailbox is full or rate limited")
)

// ParseRemoteAddress splits a remote address "<session>@<host>" into its parts.
func ParseRemoteAddress(addr string) (session, host string, err error) {
	addr = strings.TrimSpace(addr)
	i := strings.LastIndex(addr, "@")
	if i <= 0 || i == len(addr)-1 {
		return "", "", fmt.Errorf("remote address %q must be <session>@<host>", addr)
	}
	return addr[:i], addr[i+1:], nil
}

// peers returns the address book this manager was configured with.
func (m *Manager) peers() *config.Peers {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peerBook
}

// SetPeers installs the cross-host address book. It is a manager-level fact,
// not a session one: remote mail is offered to a session whose prompt is built
// later, and the inbound mailbox uses the same book for its own host name.
func (m *Manager) SetPeers(book *config.Peers) {
	m.mu.Lock()
	m.peerBook = book
	m.mu.Unlock()
}

// RemoteHost reports this host's name from the address book (empty when none).
func (m *Manager) RemoteHost() string {
	if p := m.peers(); p != nil {
		return p.Host
	}
	return ""
}

// RemotePeers lists the configured remote hosts, sorted.
func (m *Manager) RemotePeers() []string {
	return m.peers().HostNames()
}

// SetAcceptsMail turns a session's remote-mail inbox on or off. The setting is
// persisted so a serve restart keeps the switch the settings card shows.
func (m *Manager) SetAcceptsMail(name string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.ctx.Err() != nil {
		return ErrClosed
	}
	if strings.TrimSpace(name) == "" {
		return errors.New("session name is empty")
	}
	if !m.knownSessionLocked(name) {
		return ErrNotFound
	}
	if on && !m.isServiceLocked(name) {
		return errors.New("only a persistent (resident) session can accept remote mail")
	}
	if m.acceptsMail == nil {
		m.acceptsMail = make(map[string]bool)
	}
	if on {
		m.acceptsMail[name] = true
	} else {
		delete(m.acceptsMail, name)
	}
	if ab, ok := m.backend.(AcceptsMailBackend); ok {
		if err := ab.SetAcceptsMail(name, on); err != nil {
			return err
		}
	}
	return nil
}

// AcceptsMail reports whether a session's inbox accepts remote mail. Only a
// resident session can receive it, so a chat session reports false.
func (m *Manager) AcceptsMail(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acceptsMail[name] && m.isServiceLocked(name)
}

// isServiceLocked is the locked form of isService, for callers already holding m.mu.
func (m *Manager) isServiceLocked(name string) bool {
	if r, ok := m.residentLocked(name); ok && r.res != residencyNone {
		return true
	}
	w := m.entries[name]
	return w != nil && w.mode == ModeService
}

// remoteMailer binds remote mail to a session, so the sender address is the
// host's, not the model's.
type remoteMailer struct {
	m    *Manager
	from string
}

func (r remoteMailer) DeliverRemoteMail(_ string, to, text string, meta core.MailMeta) (int, error) {
	return r.m.DeliverRemoteMail(r.from, to, text, meta)
}

// SetRemoteMailer wires a worker's runtime to remote mail when the address book
// names this host: the session's own address becomes <name>@<host> and the
// reachable host names are offered in the prompt head. It returns the host
// names for the prompt; nil means remote mail is off for this run.
func (m *Manager) SetRemoteMailer(rt *role.Runtime, sessionName string) []string {
	book := m.peers()
	if book == nil || book.Host == "" || len(book.Peers) == 0 {
		return nil
	}
	rt.RemoteSelf = sessionName + "@" + book.Host
	rt.RemoteMailer = remoteMailer{m: m, from: rt.RemoteSelf}
	return book.HostNames()
}

// InboundRemoteMail is the entry point for POST /api/mailbox: a peer on another
// host delivered a message to one of this host's sessions. It applies the same
// limits as same-host delivery (UTF-8 size, hop cap, mailbox room, pair rate).
func (m *Manager) InboundRemoteMail(from, to, text string, meta core.MailMeta) (int, error) {
	return m.deliverInbound(from, to, text, meta)
}

// DeliverRemoteMail sends a message to a session on another host by its remote
// address "<session>@<host>". A local host name is delivered in-process.
func (m *Manager) DeliverRemoteMail(from, to, text string, meta core.MailMeta) (int, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	text = strings.TrimSpace(text)
	switch {
	case from == "":
		return 0, errors.New("remote mail needs a sender")
	case text == "":
		return 0, errors.New("remote mail text is empty")
	case len(text) > maxMailBytes:
		return 0, fmt.Errorf("mail is longer than %d bytes", maxMailBytes)
	}
	target, host, err := ParseRemoteAddress(to)
	if err != nil {
		return 0, err
	}
	book := m.peers()
	if book != nil && host == book.Host {
		return m.deliverInbound(from, target, text, meta)
	}
	var peer config.Peer
	if book != nil {
		peer, _ = book.Peers[host]
	}
	if peer.URL == "" {
		return 0, fmt.Errorf("unknown remote host %q; add it to peers.toml", host)
	}
	return m.postMailbox(peer, host, from, target, text, meta)
}

// postMailbox delivers one message to a peer's /api/mailbox endpoint.
func (m *Manager) postMailbox(peer config.Peer, host, from, target, text string, meta core.MailMeta) (int, error) {
	body, err := json.Marshal(map[string]any{
		"from": from, "to": target, "text": text,
		"trace": strings.TrimSpace(meta.Trace), "hops": meta.Hops,
	})
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithTimeout(m.ctx, remoteMailTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, peer.URL+"/api/mailbox", bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("build request to %s: %w", host, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if peer.Token != "" {
		req.Header.Set("Authorization", "Bearer "+peer.Token)
	}
	client := netproxy.Client(remoteMailTimeout)
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("remote mail to %s: %w", host, err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("remote mail to %s: %s: %s", host, resp.Status, strings.TrimSpace(string(msg)))
	}
	m.diag(Diagnostic{Session: from, Kind: "mail", Subject: target + "@" + host, Outcome: "queued",
		Detail: fmt.Sprintf("remote hop %d trace %s", meta.Hops, meta.Trace)})
	return 1, nil
}

// deliverInbound queues a remote message on a local session's inbox. It is the
// one path both a peer's POST /api/mailbox and a same-host remote address use,
// so the limits and event shape stay identical.
func (m *Manager) deliverInbound(from, to, text string, meta core.MailMeta) (int, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	text = strings.TrimSpace(text)
	if from == "" {
		return 0, errors.New("remote mail needs a sender")
	}
	if to == "" {
		return 0, errors.New("remote mail needs a recipient")
	}
	if text == "" {
		return 0, errors.New("remote mail text is empty")
	}
	if len(text) > maxMailBytes {
		return 0, fmt.Errorf("mail is longer than %d bytes", maxMailBytes)
	}
	if _, _, err := ParseRemoteAddress(from); err != nil {
		return 0, err
	}
	trace := strings.TrimSpace(meta.Trace)
	if trace == "" {
		trace = core.NewTrace()
	}
	hops := meta.Hops
	if hops <= 0 {
		hops = 1
	}
	if hops > core.MaxMailHops {
		return 0, fmt.Errorf("this message would be hop %d of trace %s, and the limit is %d; answer instead of forwarding",
			hops, trace, core.MaxMailHops)
	}
	m.mu.Lock()
	r, known := m.residentLocked(to)
	accepts := m.acceptsMail[to]
	m.mu.Unlock()
	if !known || r.res == residencyNone || r.id == "" {
		return 0, fmt.Errorf("%w: %q", ErrRemoteNoTarget, to)
	}
	if !accepts {
		return 0, fmt.Errorf("%w: %q", ErrRemoteClosed, to)
	}
	if err := m.mailboxHasRoom(r.id, to); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrRemoteTooBusy, err)
	}
	if err := m.admit("remote:"+from, []string{to}, to); err != nil {
		return 0, fmt.Errorf("%w: %v", ErrRemoteTooBusy, err)
	}
	ev := core.Event{
		Session: r.id, Class: core.EventPeer, Kind: "remote_mail",
		Source: "remote:" + from, Payload: text, At: time.Now(),
		Trace: trace, Hops: hops,
	}
	if err := m.queueMail(to, ev); err != nil {
		return 0, err
	}
	m.diag(Diagnostic{Session: to, Kind: "event", Outcome: "queued",
		Detail: fmt.Sprintf("remote mail from %s hop %d trace %s", from, hops, trace)})
	return 1, nil
}
