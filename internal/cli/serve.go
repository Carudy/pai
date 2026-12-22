package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/Carudy/pai/internal/config"
	"github.com/Carudy/pai/internal/hostinfo"
	"github.com/Carudy/pai/internal/netproxy"
	"github.com/Carudy/pai/internal/paths"
	"github.com/Carudy/pai/internal/runner"
	"github.com/Carudy/pai/internal/session"
	"github.com/Carudy/pai/internal/tui"
	"github.com/Carudy/pai/internal/web"
)

func serveHelp() string {
	return fmt.Sprintf(`FLAGS
  --ip, -ip <IP>                 Bind IP (default 127.0.0.1; no hostnames)
  --port, -p <port>              Bind port (default 9384)
  --max-active-sessions <n>      Live chat runtimes, idle ones evicted (default %d; config serve.max_active_sessions)
  --max-resident <n>             Prepared service runtimes, LRU-evicted (default %d, 0 = unbounded; config serve.max_resident)
  --activity-log                Log tool calls/lifecycle to stdout (default false)
  --debug-log                   Log probe verdicts, scheduler and model facts to stdout
  --token-file <path>            Token file; overrides PAI_SERVE_TOKEN
  --public-origin <origin>       Browser origin, e.g. https://pai.example.com
  --allow-origin <origin>        Extra browser origin to accept (repeatable)
  --help, -h                    Show help

Non-loopback binds and --public-origin require a token of at least 32 characters.
For reverse proxies, preserving Host is recommended. Set --public-origin when
terminating TLS or changing Host; forwarded headers are never trusted.
--allow-origin is only needed alongside --public-origin: it lets one server answer
on a second address too (a LAN IP, say) while --public-origin stays canonical. It
is not a Host allowlist, and each origin still logs in separately.
Activity logs omit reasoning and tool output; commands may contain sensitive data.
Debug logs additionally include probe output, model token counts, and scheduler
decisions: useful for auditing a service, but they can contain command output.
Remote access requires TLS or a trusted TLS terminator. Clients can run tools
with this process's permissions. Sessions use their saved workspace; new sessions default to your home directory.

--max-active-sessions bounds chat sessions that are running or waiting for an
answer; an idle one is evicted to make room, so browsing does not need a bigger
number. Resident services are counted separately by --max-resident, so a host
with many services does not use up the chat budget. Both come from config.toml's
[serve] section unless a flag is given.`, config.DefaultMaxActiveSessions, config.DefaultMaxResident)
}

// serveLimits resolves the two runtime bounds: an explicit flag wins, then the
// [serve] section of config.toml, then the built-in default.
func serveLimits(f serveFlags, cfg *config.UserConfig) (maxActive, maxResident int) {
	maxActive, maxResident = config.DefaultMaxActiveSessions, config.DefaultMaxResident
	if cfg != nil {
		maxActive, maxResident = cfg.Serve.MaxActiveSessions, cfg.Serve.MaxResident
	}
	if f.maxActiveSet {
		maxActive = f.maxActive
	}
	if f.maxResidentSet {
		maxResident = f.maxResident
	}
	return maxActive, maxResident
}

// repeatedFlag collects a flag given more than once, in order.
type repeatedFlag []string

func (r *repeatedFlag) String() string { return strings.Join(*r, ",") }

func (r *repeatedFlag) Set(value string) error {
	*r = append(*r, value)
	return nil
}

type serveFlags struct {
	ip          string
	port        int
	maxActive   int
	maxResident int
	// maxActiveSet and maxResidentSet record an explicit flag. The zero value
	// cannot stand in for "unset": 0 is meaningful for max-resident (unbounded),
	// and an unset flag must fall back to config.toml, not to zero.
	maxActiveSet   bool
	maxResidentSet bool
	acceptMail     bool
	acceptMailSet  bool
	tokenFile      string
	publicOrigin   string
	allowOrigins   repeatedFlag
	help           bool
	activityLog    bool
	debugLog       bool
}

func parseServeFlags(args []string) (serveFlags, error) {
	var f serveFlags
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.ip, "ip", "127.0.0.1", "bind IP")
	fs.IntVar(&f.port, "port", 9384, "bind port")
	fs.IntVar(&f.port, "p", 9384, "bind port")
	fs.IntVar(&f.maxActive, "max-active-sessions", 0, "maximum live chat runtimes")
	fs.IntVar(&f.maxResident, "max-resident", 0, "prepared service runtimes (0 = unbounded)")
	fs.StringVar(&f.tokenFile, "token-file", "", "token file")
	fs.StringVar(&f.publicOrigin, "public-origin", "", "canonical browser origin")
	fs.Var(&f.allowOrigins, "allow-origin", "extra browser origin to accept (repeatable)")
	fs.BoolVar(&f.acceptMail, "accept-mail", false, "accept remote mail on POST /api/mailbox")
	fs.BoolVar(&f.activityLog, "activity-log", false, "log activity to stdout")
	fs.BoolVar(&f.debugLog, "debug-log", false, "log host-side diagnostics to stdout")
	fs.BoolVar(&f.help, "help", false, "help")
	fs.BoolVar(&f.help, "h", false, "help")
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if f.help {
		return f, nil
	}
	if fs.NArg() != 0 {
		return f, errors.New("serve accepts no positional arguments")
	}
	if net.ParseIP(f.ip) == nil {
		return f, errors.New("bind address must be an IP literal")
	}
	if f.port < 1 || f.port > 65535 {
		return f, errors.New("port must be between 1 and 65535")
	}
	// Which flags were given is observed, not inferred from a value: an omitted
	// --max-resident must fall back to config.toml, while an explicit 0 means
	// unbounded, and 0 is also what the flag package leaves behind.
	publicOriginSet := false
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "public-origin":
			publicOriginSet = true
		case "max-active-sessions":
			f.maxActiveSet = true
		case "max-resident":
			f.maxResidentSet = true
		case "accept-mail":
			f.acceptMailSet = true
		}
	})
	if f.maxActiveSet && f.maxActive < 1 {
		return f, errors.New("max-active-sessions must be positive")
	}
	if f.maxResidentSet && f.maxResident < 0 {
		return f, errors.New("max-resident must not be negative")
	}
	if publicOriginSet {
		origin, err := canonicalServeOrigin(f.publicOrigin)
		if err != nil {
			return f, fmt.Errorf("--public-origin: %w", err)
		}
		f.publicOrigin = origin
	}
	// Canonicalize and de-duplicate the extras; one equal to the canonical origin
	// adds nothing, so it is dropped rather than kept as a second allowance.
	if len(f.allowOrigins) > 0 {
		seen := make(map[string]bool, len(f.allowOrigins))
		allowed := make([]string, 0, len(f.allowOrigins))
		for _, raw := range f.allowOrigins {
			origin, err := canonicalServeOrigin(raw)
			if err != nil {
				return f, fmt.Errorf("--allow-origin: %w", err)
			}
			if origin == f.publicOrigin || seen[origin] {
				continue
			}
			seen[origin] = true
			allowed = append(allowed, origin)
		}
		f.allowOrigins = allowed
	}
	return f, nil
}

func runServe(ctx context.Context, args []string, stdout io.Writer, log *tui.Logger) int {
	f, err := parseServeFlags(args)
	if err != nil {
		log.Errorf("serve: %v\n", err)
		return 1
	}
	if f.help {
		printCommandHelp(stdout, findCommand("serve"))
		return 0
	}
	token, err := serveToken(f)
	if err != nil {
		log.Errorf("serve: %v\n", err)
		return 1
	}
	cfg, err := config.LoadUserConfig()
	if err != nil {
		log.Errorf("serve: config: %v\n", err)
		return 1
	}
	if err := netproxy.Set(cfg.Proxy); err != nil {
		log.Errorf("serve: config: %v\n", err)
		return 1
	}
	maxActive, maxResident := serveLimits(f, cfg)
	// New sessions default to the user's home directory, not the directory the
	// server was started from. The launch directory is only the fallback when the
	// platform cannot name a home directory.
	cwd := paths.Home()
	if cwd == "" {
		cwd, err = os.Getwd()
		if err != nil {
			log.Errorf("serve cwd: %v\n", err)
			return 1
		}
	}
	store, err := session.Open()
	if err != nil {
		log.Errorf("open session store: %v\n", err)
		return 1
	}
	defer store.Close()
	listener, err := net.Listen("tcp", net.JoinHostPort(f.ip, fmt.Sprint(f.port)))
	if err != nil {
		log.Errorf("listen: %v\n", err)
		return 1
	}
	defer listener.Close()
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	manager := runner.New(runCtx, &serveBackend{store: store, cwd: cwd}, maxActive)
	manager.SetMaxResident(maxResident)
	// The cross-host address book: a peer list turns on remote_mail and names
	// this host in every session's prompt head. A missing peers.toml is normal and
	// leaves remote mail off.
	peers, err := config.LoadPeers()
	if err != nil {
		log.Errorf("serve: peers: %v\n", err)
		return 1
	}
	manager.SetPeers(peers)
	defer manager.Close()
	if err := manager.StartServices(); err != nil {
		log.Errorf("start services: %v\n", err)
		return 1
	}
	// The inbox identity lives with the address book (peers.toml [host]); the
	// legacy [serve] keys still work as a fallback, and --accept-mail overrides.
	acceptMail := cfg.Serve.AcceptMail
	if peers.AcceptMailSet {
		acceptMail = peers.AcceptMail
	}
	if f.acceptMailSet {
		acceptMail = f.acceptMail
	}
	mailboxToken := cfg.Serve.MailboxToken
	if peers.MailboxToken != "" {
		mailboxToken = peers.MailboxToken
	}
	if mailboxToken == "" {
		mailboxToken = token
	}
	handler := web.New(manager, web.Options{Token: token, PublicOrigin: f.publicOrigin, AllowOrigins: f.allowOrigins, ServerCwd: cwd, Identity: hostinfo.Identity(), AcceptMail: acceptMail, MailboxToken: mailboxToken})
	// Origin checks alone do not prevent DNS rebinding on unauthenticated loopback.
	host := listener.Addr().String()
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" && r.Host != host {
				http.Error(w, "invalid host", http.StatusForbidden)
				return
			}
			handler.ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	result := make(chan error, 1)
	fmt.Fprintf(stdout, "Serving http://%s (default workspace %s)\n", listener.Addr(), cwd)
	if f.activityLog {
		stopLog, logErr := startServeActivityLog(manager, stdout)
		if logErr != nil {
			log.Errorf("activity log: %v\n", logErr)
			return 1
		}
		defer stopLog()
	}
	if f.debugLog {
		stopDiag, diagErr := startServeDiagnostics(manager, stdout)
		if diagErr != nil {
			log.Errorf("debug log: %v\n", diagErr)
			return 1
		}
		defer stopDiag()
	}
	go func() { result <- server.Serve(listener) }()
	select {
	case err = <-result:
	case <-runCtx.Done():
	}
	// Closing the manager first unblocks pending questions and SSE subscribers.
	manager.Close()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if shutdownErr := server.Shutdown(shutdownCtx); shutdownErr != nil {
		server.Close()
		log.Errorf("shutdown server: %v\n", shutdownErr)
		return 1
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Errorf("serve: %v\n", err)
		return 1
	}
	return 0
}
