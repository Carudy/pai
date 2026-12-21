package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadPeers(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	// A missing file is an empty address book, not an error.
	p, err := LoadPeers()
	if err != nil || p.Host != "" || len(p.Peers) != 0 {
		t.Fatalf("missing file = (%+v, %v)", p, err)
	}

	path := filepath.Join(dir, "pai", "peers.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	content := `
[host]
name = "home"

[peers.vps]
url = "http://vps.example:9384/"
token = "tok-vps"

[peers.box]
url = "http://box.internal:9384"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAI_PEER_TOKEN_BOX", "tok-env")

	p, err = LoadPeers()
	if err != nil {
		t.Fatal(err)
	}
	if p.Host != "home" {
		t.Errorf("host = %q, want home", p.Host)
	}
	if got := p.Peers["vps"]; got.URL != "http://vps.example:9384" || got.Token != "tok-vps" {
		t.Errorf("vps = %+v, want trailing slash trimmed and token kept", got)
	}
	// A peer with no token in the file reads PAI_PEER_TOKEN_<HOST>.
	if got := p.Peers["box"]; got.Token != "tok-env" {
		t.Errorf("box token = %q, want the env fallback tok-env", got.Token)
	}
	if names := p.HostNames(); strings.Join(names, ",") != "box,vps" {
		t.Errorf("HostNames = %v, want sorted box,vps", names)
	}
}
