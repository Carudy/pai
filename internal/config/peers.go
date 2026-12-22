package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Carudy/pai/internal/paths"
)

// Peers is the cross-host address book: this installation's own name and the
// remote hosts a session may send remote mail to. It lives in its own file
// (peers.toml) so a host change never rewrites config.toml, and so the address
// book can be edited or generated independently.
type Peers struct {
	// Host is this installation's name; a session's remote address is
	// "<session>@<host>".
	Host string
	// AcceptMail opens POST /api/mailbox on this host. AcceptMailSet reports
	// whether the file said so at all, so a value here overrides the legacy
	// [serve] key while an absent one falls back to it.
	AcceptMail    bool
	AcceptMailSet bool
	// MailboxToken is the bearer token a peer must present to POST /api/mailbox
	// here. Empty falls back to the legacy [serve] key, then the serve token.
	MailboxToken string
	// Peers maps a remote host name to its base URL and inbox token.
	Peers map[string]Peer
}

// Peer is one remote host: the base URL its serve answers on and the token
// that host's mailbox accepts (its mailbox_token, or its serve token).
type Peer struct {
	URL   string
	Token string
}

// HostNames returns the remote host names in sorted order, so a rendered list
// is byte-stable across runs.
func (p *Peers) HostNames() []string {
	if p == nil {
		return nil
	}
	names := make([]string, 0, len(p.Peers))
	for name := range p.Peers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// PeersPath returns the location of the user's peers.toml.
func PeersPath() string {
	dir := paths.ConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "peers.toml")
}

type peersFile struct {
	Host struct {
		Name         string `toml:"name"`
		AcceptMail   *bool  `toml:"accept_mail"`
		MailboxToken string `toml:"mailbox_token"`
	} `toml:"host"`
	Peers map[string]struct {
		URL   string `toml:"url"`
		Token string `toml:"token"`
	} `toml:"peers"`
}

// peerTokenEnv is the environment fallback for a peer's token, e.g.
// PAI_PEER_TOKEN_VPS for [peers.vps]. Keeping the token out of the file lets a
// machine share its peers.toml without sharing credentials.
func peerTokenEnv(host string) string {
	var b strings.Builder
	b.WriteString("PAI_PEER_TOKEN_")
	for _, r := range strings.ToUpper(host) {
		switch {
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// LoadPeers reads ~/.config/pai/peers.toml. A missing file is not an error:
// it returns an empty address book (no host name, no peers).
func LoadPeers() (*Peers, error) {
	path := PeersPath()
	out := &Peers{Peers: make(map[string]Peer)}
	if path == "" {
		return out, nil
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var raw peersFile
	if err := toml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	out.Host = strings.TrimSpace(raw.Host.Name)
	if raw.Host.AcceptMail != nil {
		out.AcceptMail = *raw.Host.AcceptMail
		out.AcceptMailSet = true
	}
	out.MailboxToken = strings.TrimSpace(raw.Host.MailboxToken)
	if out.MailboxToken == "" {
		out.MailboxToken = strings.TrimSpace(os.Getenv("PAI_MAILBOX_TOKEN"))
	}
	for name, p := range raw.Peers {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		token := strings.TrimSpace(p.Token)
		if token == "" {
			token = strings.TrimSpace(os.Getenv(peerTokenEnv(name)))
		}
		out.Peers[name] = Peer{URL: strings.TrimRight(strings.TrimSpace(p.URL), "/"), Token: token}
	}
	return out, nil
}
