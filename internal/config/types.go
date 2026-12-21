package config

import (
	"strings"
	"time"

	"github.com/Carudy/pai/internal/provider"
)

// ProviderConfig holds per-provider settings from the user config.
type ProviderConfig struct {
	APIKey  string `toml:"api_key"`
	BaseURL string `toml:"base_url"`
	// Protocol selects the wire format: "" or "chat" for the OpenAI-compatible
	// chat completions API, "responses" for OpenAI's Responses API (the
	// Codex-style /responses endpoint). Unknown values are rejected when a client
	// is created.
	Protocol string `toml:"protocol"`
	// Headers are extra HTTP request headers sent with every call, e.g. a custom
	// User-Agent or the x-opencode-session routing id. They override PAI's own
	// defaults. See internal/provider for how they are resolved.
	Headers map[string]string `toml:"headers"`
}

// ConnConfig is the default target for `pai conn`, the terminal client for a
// running `pai serve`. Precedence is flags, then environment variables, then
// these values, then the built-in localhost default.
type ConnConfig struct {
	// URL is the server address. Empty means http://127.0.0.1:9384.
	URL string
	// Token is the access token for a secured server. Prefer PAI_SERVE_TOKEN so
	// the credential is not stored in a file; a value here is masked in listings.
	Token string
	// Origin overrides the origin sent on mutations. Only needed when the server
	// was started with --public-origin (a reverse proxy).
	Origin string
}

// Serve limits bound what a running server keeps in memory. They are separate
// because the two kinds of runtime behave differently: a chat worker is one
// instruction and can be evicted when idle, while a resident service is prepared
// once and sleeps between wakes. A serve flag still wins over these values.
type ServeConfig struct {
	// MaxActiveSessions bounds live chat runtimes (busy or waiting for an answer);
	// an idle one is evicted to make room. It never counts resident services.
	MaxActiveSessions int
	// MaxResident bounds prepared service runtimes, evicted least-recently-used.
	// Zero means unbounded.
	MaxResident int
	// AcceptMail opens POST /api/mailbox, the cross-host inbox. Off by default:
	// an installation that does not run peers exposes no inbound endpoint.
	AcceptMail bool
	// MailboxToken is the dedicated bearer token for the mailbox endpoint. Empty
	// means the serve token is accepted, which lets any peer holding it call the
	// whole API; a separate token is the safer default once peers are real.
	MailboxToken string
}

// Built-in serve limits. The chat bound is generous because an idle worker is
// evicted on demand, so the number only has to cover how many sessions a person
// drives at once; the service bound covers a host running many groups.
const (
	DefaultMaxActiveSessions = 16
	DefaultMaxResident       = 32
)

// ContextConfig controls how the conversation is kept within the model's context
// window: shortening a single tool observation, and eliding old observations from
// the replayed history. All values come from the [context] section of config.toml
// with built-in defaults, so an omitted key keeps its default.
type ContextConfig struct {
	// Byte budgets for one observation fed back to the model.
	ExecLimit   int // execute/remote output
	SearchLimit int // websearch result
	PaperLimit  int // papersearch result, preserving complete records

	// Lines kept from the head and tail of an observation that must be shortened.
	// The tail matters: errors and summaries land at the end of command output.
	HeadLines int
	TailLines int

	// Compaction of older history. The last KeepTurns user turns are replayed
	// verbatim (a turn is one user instruction plus every tool call the model makes
	// to answer it, so a long turn is never cut mid-task); tool observations older
	// than that are elided to a head and a tail once the history reaches
	// ElideAfterTokens, and observations smaller than ElideMinBytes are left alone.
	// ElideHeadLines and ElideTailLines say how much of an elided observation
	// survives: the head names the command, the tail carries the error or summary.
	// Zero ElideAfterTokens derives the trigger; see ElideLimit.
	KeepTurns        int
	ElideAfterTokens int
	ElideMinBytes    int
	ElideHeadLines   int
	ElideTailLines   int

	// ElideKeepReadTurns bounds the read-page exemption to that many of the newest
	// turns. A read page is one page of a file, with its line range in the header,
	// so eliding it makes the header wrong; but a page read many turns ago is about
	// code the run has since changed, and it is the observation most worth
	// releasing. Zero derives it from KeepTurns' scale (see ReadKeepTurns); a
	// negative value keeps every read page, the pure exemption.
	ElideKeepReadTurns int

	// KeepTokens is the size floor for the verbatim tail when the destructive
	// layer runs: the window keeps at least this many estimated tokens (or all the
	// history, if smaller) on top of KeepTurns, so a compaction set off by one huge
	// turn does not summarize the context the current task still depends on. Zero
	// derives it from the summarization budget; see KeepTokensFor.
	KeepTokens int

	// SummarizeAfterTokens turns on the second compression layer: when the last
	// prompt exceeded this many tokens, the oldest turns are replaced by a handoff
	// note (see chat.Summarize) and only the last KeepTurns turns are kept
	// verbatim. The note also seeds the user's own instructions and the decisions
	// the conversation accepted, verbatim and outside the model's prose, so a terse
	// note cannot paraphrase away what was actually asked for.
	//
	// Zero disables automatic summarizing; /compact triggers the same path on
	// demand. The default is 200000, because past that point every request pays for
	// history that is unlikely to matter again.
	SummarizeAfterTokens int
}

// DefaultElideAfterTokens is the elision trigger used when neither
// elide_after_tokens nor summarize_after_tokens is set: without a declared budget,
// this is the size at which stale tool output is worth trimming, so a session that
// never summarizes still cannot grow without bound.
const DefaultElideAfterTokens = 100_000

// ElideLimit reports the size, in estimated tokens of the history itself, at which
// old observations are elided. ElideAfterTokens wins when set; otherwise half the
// summarization budget is used, so the free trim happens before the model is asked
// to summarize; otherwise DefaultElideAfterTokens.
//
// The measure is the history rather than the composed prompt: elision can only act
// on the turns, and estimating them here keeps CompactHistory a pure function of the
// history and the config, with no clock and no session state to thread through.

// defaultElideKeepReadTurns keeps the newest 25 turns' read pages whole. The number
// is deliberately larger than KeepTurns: the verbatim window is where a run lives,
// and the read window lets it still quote what it read just before that.
const defaultElideKeepReadTurns = 25

// ReadKeepTurns reports the window of newest turns whose read pages are exempt from
// elision. Zero derives it from KeepTurns (a multiple, floored at the default) so a
// session that keeps a long verbatim tail also keeps the pages it read in it; a
// negative value is the unbounded exemption, passed through unchanged.
func (c ContextConfig) ReadKeepTurns() int {
	if c.ElideKeepReadTurns != 0 {
		return c.ElideKeepReadTurns
	}
	return max(defaultElideKeepReadTurns, c.KeepTurns*4)
}

// ElideLimit reports the size, in estimated tokens of the history itself, at which
// old observations are elided. ElideAfterTokens wins when set; otherwise half the
// summarization budget is used, so the free trim happens before the model is asked
// to summarize; otherwise DefaultElideAfterTokens.
//
// The measure is the history rather than the composed prompt: elision can only act
// on the turns, and estimating them here keeps CompactHistory a pure function of the
// history and the config, with no clock and no session state to thread through.
func (c ContextConfig) ElideLimit() int {
	switch {
	case c.ElideAfterTokens > 0:
		return c.ElideAfterTokens
	case c.SummarizeAfterTokens > 0:
		return c.SummarizeAfterTokens / 2
	default:
		return DefaultElideAfterTokens
	}
}

// DefaultMaxToolCalls is how many tool calls one reply may carry when
// tool.max_tool_calls is unset. Four is a judgement call: it saves the reply round
// trips that actually recur (a few independent reads, or the same edit in a few
// files) while keeping one approval and one transcript entry reviewable. The
// calls run in order, not concurrently, so this is a bound on how much a single
// reply can set in motion, not a parallelism setting.
const DefaultMaxToolCalls = 4

// MaxToolCallsFor reports the effective batch limit.
func (c *UserConfig) MaxToolCallsFor() int {
	if c != nil && c.MaxToolCalls > 0 {
		return c.MaxToolCalls
	}
	return DefaultMaxToolCalls
}

// The verbatim tail is sized as a share of the session's own compaction budget
// rather than a fixed count: a 666k budget keeps ~66k, the default 200k keeps a
// quarter as before (50k), and a tiny 32k budget is bounded by half so compaction
// still has something to fold. PAI knows only the budget the session declared,
// not a model's context window, so the budget is the only ratio available.
const (
	DefaultKeepTokensFraction = 10
	DefaultKeepTokensFloor    = 60000
)

// KeepTokensFor reports the estimated-token floor of the verbatim window when a
// compaction runs. A configured KeepTokens is a floor too: the larger of it and
// the budget's share wins, so raising the budget grows the kept tail with it. The
// result is capped at half the budget so a compaction always has a span to fold.
func (c ContextConfig) KeepTokensFor() int {
	budget := c.SummarizeAfterTokens
	if budget <= 0 {
		budget = c.ElideLimit()
	}
	keep := budget / DefaultKeepTokensFraction
	floor := DefaultKeepTokensFloor
	// A smaller budget keeps the old quarter: the 60k floor is for a session
	// that declared a large budget, not for one that never raised it.
	if q := budget / 4; q < floor {
		floor = q
	}
	if c.KeepTokens > 0 {
		floor = c.KeepTokens
	}
	if keep < floor {
		keep = floor
	}
	if max := budget / 2; max > 0 && keep > max {
		keep = max
	}
	return keep
}

// tomlConfig mirrors the structure of ~/.config/pai/config.toml.
type tomlConfig struct {
	Providers map[string]ProviderConfig `toml:"providers"`
	App       struct {
		DefaultModel    string                   `toml:"default_model"`
		DefaultRole     string                   `toml:"default_role"`
		Streaming       *bool                    `toml:"streaming"`
		ReasoningEffort provider.ReasoningEffort `toml:"reasoning"`
		Interactive     bool                     `toml:"interactive"`
		// MaxOutputTokens is an optional cap on generated tokens. Zero leaves the
		// provider's default in place; a model that consistently ends with
		// finish_reason=length needs a larger cap here (or a smaller task).
		MaxOutputTokens int `toml:"max_output_tokens"`
		// JSONSchema requests response_format json_schema instead of json_object.
		// It constrains the reply envelope at the provider, but support is uneven
		// (and likely ignored while streaming), so it stays opt-in.
		JSONSchema bool `toml:"json_schema"`
		// PresetModels are provider:model suggestions offered by frontends; a
		// suggestion list, never an allowlist.
		PresetModels []string `toml:"preset_models"`
	} `toml:"app"`
	Context struct {
		ExecLimit        int `toml:"exec_limit"`
		SearchLimit      int `toml:"search_limit"`
		PaperLimit       int `toml:"paper_limit"`
		HeadLines        int `toml:"head_lines"`
		TailLines        int `toml:"tail_lines"`
		KeepTurns        int `toml:"keep_turns"`
		ElideAfterTokens int `toml:"elide_after_tokens"`
		ElideMinBytes    int `toml:"elide_min_bytes"`
		ElideHeadLines   int `toml:"elide_head_lines"`
		ElideTailLines   int `toml:"elide_tail_lines"`
		// ElideKeepReadTurns is how many of the newest turns keep their read pages
		// whole. Older ones are elided like any other observation: a page read many
		// turns ago is either about code that has since been edited, or can be read
		// again for a fraction of what it costs to resend every turn. Negative keeps
		// every read page (the pure exemption).
		ElideKeepReadTurns   int `toml:"elide_keep_read_turns"`
		KeepTokens           int `toml:"keep_tokens"`
		SummarizeAfterTokens int `toml:"summarize_after_tokens"`
	} `toml:"context"`
	Net struct {
		// Proxy is the HTTP proxy for PAI's own outbound calls (model providers,
		// web search, papersearch, custom http tools, upgrade). Empty leaves
		// proxy-from-environment; "direct" forces no proxy. localhost/loopback
		// requests never go through it.
		Proxy string `toml:"proxy"`
	} `toml:"net"`
	Tool struct {
		// SearchProviders is the ordered list of web search backends to try; first
		// with a key that answers wins. SearchProvider is the single-value / CLI
		// form, and also accepts a comma-separated list.
		SearchProviders []string `toml:"search_providers"`
		SearchProvider  string   `toml:"search_provider"`
		BraveAPIKey     string   `toml:"brave_api_key"`
		TavilyAPIKey    string   `toml:"tavily_api_key"`
		// SearxngURL is a self-hosted SearXNG instance's base URL (no key);
		// empty means the searxng provider is not configured.
		SearxngURL        string   `toml:"searxng_url"`
		OpenAlexAPIKey    string   `toml:"openalex_api_key"`
		PaperSearchSource string   `toml:"papersearch_source"`
		PaperSearchEmail  string   `toml:"papersearch_email"`
		TrustedCmds       []string `toml:"trusted_cmds"`
		TrustedTools      []string `toml:"trusted_tools"`
		TrustedProjects   []string `toml:"trusted_projects"`
		// TrustedPaths are directories inside which the file tools (edit, write,
		// and read when ConfirmRead is set) need no confirmation — the "trusted
		// working place". Empty trusts nothing.
		TrustedPaths []string `toml:"trusted_paths"`
		// ConfirmRead also requires confirmation to read a file outside
		// TrustedPaths. Off by default: a read is non-destructive, but sending a
		// file outside the workspace to the model is the main exfiltration path.
		ConfirmRead bool `toml:"confirm_read"`
		// RemoteShell wraps remote commands as "<shell> -lc <cmd>" so a login
		// shell loads the remote PATH/env. Empty (the default) runs the command
		// through the remote login shell non-interactively, exactly as ssh does.
		RemoteShell string `toml:"remote_shell"`
		// CmdTimeoutSeconds bounds one local command. 0 (the default) means no
		// timeout: with working cancellation, Ctrl+C is the control, and legitimate
		// long builds should not be cut off.
		CmdTimeoutSeconds int `toml:"cmd_timeout_seconds"`
		// MaxToolCalls bounds how many tool calls one reply may carry. A batch
		// saves a model round trip per extra call, but the calls run in order and
		// the whole batch is approved together, so the limit keeps a single reply
		// from becoming an unattended script. Zero derives the default.
		MaxToolCalls int `toml:"max_tool_calls"`
	} `toml:"tool"`
	Session struct {
		Persist  bool `toml:"persist"`
		MaxTurns int  `toml:"max_turns"`
		// RecapTurns is a pointer so an explicit 0 (disable) is distinguishable
		// from an omitted key (use the built-in default).
		RecapTurns *int `toml:"recap_turns"`
		// RewindBackup is a pointer so an explicit false is distinguishable from an
		// omitted key (default on): before a rewind truncates a session, snapshot
		// its current turns into a rolling backup session.
		RewindBackup *bool `toml:"rewind_backup"`
	} `toml:"session"`
	Conn struct {
		URL    string `toml:"url"`
		Token  string `toml:"token"`
		Origin string `toml:"origin"`
	} `toml:"conn"`
	Serve struct {
		// Pointers so an omitted key keeps the built-in default: 0 is a meaningful
		// value for max_resident (unbounded).
		MaxActiveSessions *int   `toml:"max_active_sessions"`
		MaxResident       *int   `toml:"max_resident"`
		AcceptMail        bool   `toml:"accept_mail"`
		MailboxToken      string `toml:"mailbox_token"`
	} `toml:"serve"`
}

// UserConfig is PAI's configuration: everything here comes from config.toml,
// role-extra.toml, or the environment.
//
// Runtime state for a single run — the LLM client, the logger, whether the
// session is interactive — deliberately does NOT live here; see role.Session.
// Keeping that separation is what lets config stay a near-leaf package.
type UserConfig struct {
	ProvidersConfigs map[string]ProviderConfig
	DefaultModel     string
	DefaultRole      string
	Streaming        bool
	ReasoningEffort  provider.ReasoningEffort
	Interactive      bool
	// MaxOutputTokens is the optional per-request output cap. Zero means the
	// provider's own default.
	MaxOutputTokens int
	// JSONSchema asks the provider for a JSON Schema response format rather than
	// plain JSON mode. Off by default: it is only useful where the endpoint
	// enforces it, and a provider that does not understand the field may reject
	// the request.
	JSONSchema bool
	// Proxy is the HTTP proxy for outbound calls; empty means proxy-from-environment.
	Proxy string
	// SearchProviders is the ordered priority list of web search backends.
	SearchProviders []string
	SearchProvider  string
	BraveAPIKey     string
	TavilyAPIKey    string
	SearxngURL      string
	// OpenAlexAPIKey raises the OpenAlex daily budget; the env fallback is
	// OPENALEX_API_KEY or OPENALEX_KEY. OpenAlex works without one.
	OpenAlexAPIKey string
	// PaperSearchSource is a source or comma-separated list (openalex, arxiv,
	// crossref); several sources are queried in parallel and merged.
	PaperSearchSource string
	// PaperSearchEmail optionally identifies Crossref requests for its polite pool.
	PaperSearchEmail string
	TrustedCmds      []string
	// TrustedTools are custom tool names trusted by default. Unlike
	// trusted_cmds, the unit is the tool name, not an executable. Project tools
	// are never covered by this list.
	TrustedTools []string
	// TrustedProjects are workspace roots whose .pai/tools/*.toml definitions are
	// loaded. A cloned repository is untrusted by default; project tools are
	// session-only and never persisted to trusted_tools.
	TrustedProjects []string

	// TrustedPaths are directories inside which file edits/creates (and reads,
	// when ConfirmRead is set) are applied without a prompt. Empty means every
	// mutation is confirmed. See tool.IsTrustedPath.
	TrustedPaths []string
	// ConfirmRead requires a prompt to read a file outside TrustedPaths.
	ConfirmRead bool

	// RemoteShell, when set, runs remote commands through a login shell so the
	// remote PATH/env is loaded (e.g. nix profiles come from /etc/profile). A bare
	// name like "bash" is invoked as "bash -lc <cmd>"; a value containing a space
	// is used verbatim as the prefix. Empty means ssh's default (no wrapper).
	RemoteShell string

	// CmdTimeout bounds a single local command. Zero disables it (the default):
	// cancellation via Ctrl+C is the control, so long builds are not cut off.
	CmdTimeout time.Duration

	// MaxToolCalls bounds how many tool calls one reply may carry; 0 means
	// DefaultMaxToolCalls. See the Tool section for why there is a limit at all.
	MaxToolCalls int

	// RoleExtra is user-supplied text appended to the selected role's intro,
	// loaded from ~/.config/pai/role-extra.toml. There is no replace mode: a
	// user who wants a different intro defines a custom role instead.
	RoleExtra string
	// RoleExtraTools are tool names the user added to the selected role in the
	// same file. They extend the role's declared list; resolution still rejects
	// unknown names.
	RoleExtraTools []string

	// Truncation and compaction for output fed back to the model.
	Context ContextConfig

	// Conn is the default target for `pai conn`.
	Conn ConnConfig

	// Serve holds the default concurrency bounds for `pai serve`; the command's
	// flags override them.
	Serve ServeConfig

	// SessionPersist makes every run persist to an auto-named session, even
	// without -s/--attach/--continue. SessionMaxTurns caps how many resumed
	// turns are replayed (0 = all). SessionRecapTurns is how many recent
	// exchanges are echoed back to the user when resuming (0 = no recap).
	SessionPersist    bool
	SessionMaxTurns   int
	SessionRecapTurns int
	// SessionRewindBackup snapshots a session before a rewind truncates it, into a
	// rolling per-session backup, so nothing is permanently lost. Default on.
	SessionRewindBackup bool

	// Provider and Model are derived from DefaultModel's "provider:model" form.
	Provider string
	Model    string

	// PresetModels are extra provider:model suggestions for frontends (the web
	// model dropdown). They are suggestions only, never an allowlist, and are
	// cleaned to well-formed, de-duplicated provider:model entries on load.
	PresetModels []string
}

// Redacted returns a copy that is safe to log: provider API keys and the
// search key are masked. Debug output would otherwise print live credentials.
func (cfg *UserConfig) Redacted() *UserConfig {
	dup := *cfg
	if cfg.ProvidersConfigs != nil {
		dup.ProvidersConfigs = make(map[string]ProviderConfig, len(cfg.ProvidersConfigs))
		for name, pc := range cfg.ProvidersConfigs {
			pc.APIKey = MaskSecret(pc.APIKey)
			dup.ProvidersConfigs[name] = pc
		}
	}
	dup.TavilyAPIKey = MaskSecret(cfg.TavilyAPIKey)
	dup.BraveAPIKey = MaskSecret(cfg.BraveAPIKey)
	dup.OpenAlexAPIKey = MaskSecret(cfg.OpenAlexAPIKey)
	dup.Conn.Token = MaskSecret(cfg.Conn.Token)
	return &dup
}

// cleanModels trims each entry, drops empties and duplicates, and keeps only
// provider:model forms, so a stray entry never becomes a broken frontend
// suggestion. Order is preserved so the author controls the dropdown order.
func cleanModels(models []string) []string {
	clean := make([]string, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, m := range models {
		m = strings.TrimSpace(m)
		if m == "" || !strings.Contains(m, ":") || seen[m] {
			continue
		}
		seen[m] = true
		clean = append(clean, m)
	}
	return clean
}

// MaskSecret renders a secret as a presence hint, never its contents. Use it for
// logs and diagnostics, which must never carry a usable credential.
func MaskSecret(s string) string {
	if s == "" {
		return ""
	}
	return "****"
}

// cleanSearchProviders merges the list form and the single/comma form into one
// ordered priority list, lowercased, de-duplicated, keeping only known providers.
func cleanSearchProviders(list []string, single string) []string {
	var raw []string
	raw = append(raw, list...)
	if strings.TrimSpace(single) != "" {
		raw = append(raw, strings.Split(single, ",")...)
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, p := range raw {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" || seen[p] {
			continue
		}
		if p != "brave" && p != "tavily" && p != "searxng" {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// SearchOrder is the configured search provider priority, or the default
// (brave, then tavily) when nothing is set.
func (cfg *UserConfig) SearchOrder() []string {
	if len(cfg.SearchProviders) > 0 {
		return cfg.SearchProviders
	}
	return []string{"brave", "tavily"}
}

// SecretHint renders a secret for a human-facing display: empty stays empty,
// otherwise the last few characters are shown so two keys can be told apart.
func SecretHint(s string) string {
	if s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= 4 {
		return "****"
	}
	return "****" + string(r[len(r)-4:])
}

func defaultConfig() *UserConfig {
	return &UserConfig{
		DefaultModel:      "deepseek:deepseek-v4-flash",
		DefaultRole:       "devops",
		PaperSearchSource: "openalex,arxiv,crossref",
		Streaming:         true,
		ProvidersConfigs:  make(map[string]ProviderConfig),
		Context: ContextConfig{
			// 12000 fits a whole source file's worth of grep context in one observation.
			// At 8000 a `sed -n 1,200p` of a dense file was silently truncated, which
			// cost a second call to see the rest; the extra 4k is cheaper than that call.
			ExecLimit:        12000,
			SearchLimit:      8000,
			PaperLimit:       16384,
			HeadLines:        80,
			TailLines:        40,
			KeepTurns:        4,
			ElideAfterTokens: 0,
			ElideMinBytes:    1000,
			ElideHeadLines:   12,
			ElideTailLines:   8,
			// Keeping the newest 25 turns' read pages freed 54-66% of the read bytes
			// at each measured compaction, while every page the run was still working
			// from survived.
			ElideKeepReadTurns: defaultElideKeepReadTurns,
			// Past ~200k the per-turn cost and latency both climb with every request,
			// and the oldest turns are the least likely to matter again. The verbatim
			// tail keeps a quarter of it (KeepTokensFor) plus the last KeepTurns turns,
			// and the summary is seeded with the user's own words and an archive.
			SummarizeAfterTokens: 200000,
		},
		SessionRecapTurns:   3,
		SessionRewindBackup: true,
		Serve: ServeConfig{
			MaxActiveSessions: DefaultMaxActiveSessions,
			MaxResident:       DefaultMaxResident,
		},
	}
}

// fromTOML copies parsed TOML values into the flat UserConfig. Empty strings are
// ignored so an omitted key keeps its built-in default.
func (cfg *UserConfig) fromTOML(raw *tomlConfig) {
	cfg.ProvidersConfigs = raw.Providers
	cfg.PresetModels = cleanModels(raw.App.PresetModels)
	switch {
	case raw.App.DefaultModel != "":
		cfg.DefaultModel = raw.App.DefaultModel
	case len(cfg.PresetModels) > 0:
		// No default_model configured: fall back to the first preset, so a
		// presets-only config still has a usable model instead of the built-in one.
		cfg.DefaultModel = cfg.PresetModels[0]
	}
	if raw.App.DefaultRole != "" {
		cfg.DefaultRole = raw.App.DefaultRole
	}
	if raw.App.Streaming != nil {
		cfg.Streaming = *raw.App.Streaming
	}
	cfg.ReasoningEffort = raw.App.ReasoningEffort
	cfg.MaxOutputTokens = max(raw.App.MaxOutputTokens, 0)
	cfg.JSONSchema = raw.App.JSONSchema
	cfg.Interactive = raw.App.Interactive
	cfg.Proxy = strings.TrimSpace(raw.Net.Proxy)
	cfg.SearchProviders = cleanSearchProviders(raw.Tool.SearchProviders, raw.Tool.SearchProvider)
	cfg.BraveAPIKey = strings.TrimSpace(raw.Tool.BraveAPIKey)
	cfg.TavilyAPIKey = strings.TrimSpace(raw.Tool.TavilyAPIKey)
	cfg.SearxngURL = strings.TrimSpace(raw.Tool.SearxngURL)
	cfg.OpenAlexAPIKey = strings.TrimSpace(raw.Tool.OpenAlexAPIKey)
	if raw.Tool.PaperSearchSource != "" {
		cfg.PaperSearchSource = strings.ToLower(strings.TrimSpace(raw.Tool.PaperSearchSource))
	}
	cfg.PaperSearchEmail = strings.TrimSpace(raw.Tool.PaperSearchEmail)
	cfg.TrustedCmds = raw.Tool.TrustedCmds
	cfg.TrustedTools = raw.Tool.TrustedTools
	cfg.TrustedProjects = raw.Tool.TrustedProjects
	cfg.TrustedPaths = raw.Tool.TrustedPaths
	cfg.ConfirmRead = raw.Tool.ConfirmRead
	cfg.RemoteShell = raw.Tool.RemoteShell
	if raw.Tool.CmdTimeoutSeconds > 0 {
		cfg.CmdTimeout = time.Duration(raw.Tool.CmdTimeoutSeconds) * time.Second
	}
	if raw.Tool.MaxToolCalls > 0 {
		cfg.MaxToolCalls = raw.Tool.MaxToolCalls
	}
	cfg.SessionPersist = raw.Session.Persist
	cfg.SessionMaxTurns = raw.Session.MaxTurns
	if raw.Session.RecapTurns != nil {
		cfg.SessionRecapTurns = *raw.Session.RecapTurns
	}
	if raw.Session.RewindBackup != nil {
		cfg.SessionRewindBackup = *raw.Session.RewindBackup
	}
	cfg.Conn = ConnConfig{
		URL:    strings.TrimSpace(raw.Conn.URL),
		Token:  strings.TrimSpace(raw.Conn.Token),
		Origin: strings.TrimSpace(raw.Conn.Origin),
	}
	if raw.Serve.MaxActiveSessions != nil {
		cfg.Serve.MaxActiveSessions = max(*raw.Serve.MaxActiveSessions, 1)
	}
	if raw.Serve.MaxResident != nil {
		cfg.Serve.MaxResident = max(*raw.Serve.MaxResident, 0)
	}
	cfg.Serve.AcceptMail = raw.Serve.AcceptMail
	cfg.Serve.MailboxToken = strings.TrimSpace(raw.Serve.MailboxToken)
	ctx := raw.Context
	if ctx.ExecLimit > 0 {
		cfg.Context.ExecLimit = ctx.ExecLimit
	}
	if ctx.SearchLimit > 0 {
		cfg.Context.SearchLimit = ctx.SearchLimit
	}
	if ctx.PaperLimit > 0 {
		cfg.Context.PaperLimit = ctx.PaperLimit
	}
	if ctx.HeadLines > 0 {
		cfg.Context.HeadLines = ctx.HeadLines
	}
	if ctx.TailLines > 0 {
		cfg.Context.TailLines = ctx.TailLines
	}
	if ctx.KeepTurns > 0 {
		cfg.Context.KeepTurns = ctx.KeepTurns
	}
	if ctx.ElideAfterTokens > 0 {
		cfg.Context.ElideAfterTokens = ctx.ElideAfterTokens
	}
	if ctx.ElideMinBytes > 0 {
		cfg.Context.ElideMinBytes = ctx.ElideMinBytes
	}
	if ctx.ElideHeadLines > 0 {
		cfg.Context.ElideHeadLines = ctx.ElideHeadLines
	}
	if ctx.ElideTailLines > 0 {
		cfg.Context.ElideTailLines = ctx.ElideTailLines
	}
	// Any value, including a negative one, is a real setting here: negative is how
	// an operator asks for the unbounded exemption.
	if ctx.ElideKeepReadTurns != 0 {
		cfg.Context.ElideKeepReadTurns = ctx.ElideKeepReadTurns
	}
	if ctx.KeepTokens > 0 {
		cfg.Context.KeepTokens = ctx.KeepTokens
	}
	if ctx.SummarizeAfterTokens > 0 {
		cfg.Context.SummarizeAfterTokens = ctx.SummarizeAfterTokens
	}
}
