// Package app implements the mochicli commands.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/kevintram/mochicli/internal/cache"
	"github.com/kevintram/mochicli/internal/config"
	"github.com/kevintram/mochicli/internal/mochi"
	"github.com/kevintram/mochicli/internal/output"
)

// Version is the mochicli version. JSON field names are its stable API.
const Version = "0.1.0"

// Exit codes, matching bearcli.
const (
	ExitOK       = 0
	ExitBusiness = 1
	ExitUsage    = 64
)

// App holds everything a command run needs. Tests build one with a fake
// server and in-memory streams.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
	Home   string
	Now    func() time.Time
	// NewClient builds the API client. It defaults to the production API
	// with the key from the environment or Keychain.
	NewClient func(key string) *mochi.Client
	// LoadKey returns the API key. Defaults to config.LoadKey.
	LoadKey func() (string, error)
	// MCP is set when commands run inside the MCP server.
	MCP bool

	client *mochi.Client
	cfg    *config.Config
	// jsonOut is set once a command's --format json has parsed, so errors
	// are reported as JSON on stdout.
	jsonOut bool
}

// New returns an App wired to the process.
func New() *App {
	home, _ := os.UserHomeDir()
	return &App{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Getenv: os.Getenv,
		Home:   home,
		Now:    time.Now,
	}
}

// Error is a business or usage error with a stable code.
type Error struct {
	Code string
	Msg  string
	Exit int
	// Detail is extra structured data for JSON errors, such as candidates.
	Detail any
	// Silent suppresses the JSON error document when the command already
	// printed one that reports the failure.
	Silent bool
}

func (e *Error) Error() string { return e.Msg }

func usageErr(format string, a ...any) *Error {
	return &Error{Code: "usage", Msg: fmt.Sprintf(format, a...), Exit: ExitUsage}
}

func bizErr(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...), Exit: ExitBusiness}
}

// classify maps any error to an *Error.
func classify(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var api *mochi.Error
	if errors.As(err, &api) {
		code := "api"
		switch {
		case api.Status == 401 || api.Status == 403:
			code = "auth"
		case api.Status == 404:
			code = "not_found"
		case api.Status == 409:
			code = "conflict"
		case api.Status == 422:
			code = "validation"
		case api.Status == 429:
			code = "rate_limited"
		}
		return &Error{Code: code, Msg: api.Error(), Exit: ExitBusiness, Detail: api.Fields}
	}
	if errors.Is(err, cache.ErrNoCache) {
		return &Error{Code: "no_cache", Msg: err.Error(), Exit: ExitBusiness}
	}
	if errors.Is(err, config.ErrNoKey) {
		return &Error{Code: "auth", Msg: err.Error(), Exit: ExitBusiness}
	}
	return &Error{Code: "error", Msg: err.Error(), Exit: ExitBusiness}
}

// Ctx is passed to a command's Run.
type Ctx struct {
	*App
	Context context.Context
	Cmd     *Command
	P       Parsed
	Format  output.Format
	Fields  []string
}

// Client returns the API client, loading the key on first use.
func (a *App) Client() (*mochi.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	load := a.LoadKey
	if load == nil {
		load = func() (string, error) { return config.LoadKey(a.Getenv) }
	}
	key, err := load()
	if err != nil {
		return nil, err
	}
	if a.NewClient != nil {
		a.client = a.NewClient(key)
	} else {
		a.client = mochi.New(key)
	}
	return a.client, nil
}

// Config returns the loaded config file.
func (a *App) Config() (config.Config, error) {
	if a.cfg != nil {
		return *a.cfg, nil
	}
	c, err := config.Load(config.Path(a.Getenv, a.Home), a.Home)
	if err != nil {
		return c, err
	}
	a.cfg = &c
	return c, nil
}

// Run runs mochicli with argv (without the program name) and returns the
// exit code.
func (a *App) Run(ctx context.Context, argv []string) int {
	a.jsonOut = false
	err := a.run(ctx, argv)
	if err == nil {
		return ExitOK
	}
	e := classify(err)
	if e.Silent {
		return e.Exit
	}
	if a.jsonOut || (e.Code == "usage" && wantsJSON(argv)) {
		body := map[string]any{"code": e.Code, "message": e.Msg}
		if e.Detail != nil {
			body["detail"] = e.Detail
		}
		output.WriteJSON(a.Stdout, map[string]any{"error": body})
	} else {
		fmt.Fprintf(a.Stderr, "mochicli: %s\n", e.Msg)
	}
	return e.Exit
}

// wantsJSON guesses the output format from raw argv, for usage errors
// raised before options parse.
func wantsJSON(argv []string) bool {
	for i, s := range argv {
		if s == "--format=json" || (s == "--format" && i+1 < len(argv) && argv[i+1] == "json") {
			return true
		}
	}
	return false
}

func (a *App) run(ctx context.Context, argv []string) error {
	if len(argv) == 0 {
		fmt.Fprint(a.Stdout, rootHelp())
		return nil
	}
	switch argv[0] {
	case "-h", "--help":
		fmt.Fprint(a.Stdout, rootHelp())
		return nil
	case "-v", "--version":
		fmt.Fprintln(a.Stdout, Version)
		return nil
	case "help":
		return a.help(argv[1:])
	case "--generate-completion-script":
		if len(argv) != 2 {
			return usageErr("usage: mochicli --generate-completion-script zsh|bash|fish")
		}
		s, err := completionScript(argv[1])
		if err != nil {
			return err
		}
		fmt.Fprint(a.Stdout, s)
		return nil
	}

	cmd, rest := lookup(argv)
	if cmd == nil {
		if g := groupFor(argv); g != "" {
			if n := len(strings.Fields(g)); len(argv) == n+1 && (argv[n] == "-h" || argv[n] == "--help") {
				argv = argv[:n]
			}
			if len(argv) > len(strings.Fields(g)) {
				return usageErr("unknown command `mochicli %s`; see `mochicli help %s`", strings.Join(argv[:len(strings.Fields(g))+1], " "), g)
			}
			fmt.Fprint(a.Stdout, groupHelp(g))
			return nil
		}
		return usageErr("unknown command %q; see `mochicli --help`", argv[0])
	}
	p, err := cmd.parse(rest)
	if err != nil {
		return err
	}
	if p.Has("help") {
		fmt.Fprint(a.Stdout, cmd.help())
		return nil
	}
	a.jsonOut = p.Get("format") == "json"
	if p.Has("if-hash") && p.Get("if-hash") == "" {
		return usageErr("--if-hash is empty")
	}
	c := &Ctx{App: a, Context: ctx, Cmd: cmd, P: p, Format: output.TSV}
	if cmd.Table != nil {
		if s := p.Get("format"); s != "" {
			if c.Format, err = output.ParseFormat(s); err != nil {
				return usageErr("%v", err)
			}
		}
		if c.Fields, err = cmd.Table.Select(p.Get("fields")); err != nil {
			return usageErr("%v", err)
		}
	}
	if a.MCP && cmd.NeedsHash && !p.Has("if-hash") && !p.Has("dry-run") {
		return usageErr("`%s` needs --if-hash in MCP mode; read the card's hash with `cards cat --format json` first", cmd.Path)
	}
	return cmd.Run(c)
}

// lookup finds the longest command path that prefixes argv.
func lookup(argv []string) (*Command, []string) {
	for n := min(3, len(argv)); n > 0; n-- {
		path := strings.Join(argv[:n], " ")
		for _, c := range commands {
			if c.Path == path {
				return c, argv[n:]
			}
		}
	}
	return nil, nil
}

// groupFor returns the deepest group that prefixes argv.
func groupFor(argv []string) string {
	best := ""
	for _, g := range groups {
		n := len(strings.Fields(g.Path))
		if n <= len(argv) && strings.Join(argv[:n], " ") == g.Path && len(g.Path) > len(best) {
			best = g.Path
		}
	}
	return best
}

func (a *App) help(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(a.Stdout, rootHelp())
		return nil
	}
	if len(args) == 1 && args[0] == "all" {
		fmt.Fprint(a.Stdout, helpAll())
		return nil
	}
	if cmd, rest := lookup(args); cmd != nil && len(rest) == 0 {
		fmt.Fprint(a.Stdout, cmd.help())
		return nil
	}
	if g := groupFor(args); g != "" && len(strings.Fields(g)) == len(args) {
		fmt.Fprint(a.Stdout, groupHelp(g))
		return nil
	}
	return usageErr("no help for %q", strings.Join(args, " "))
}

func rootHelp() string {
	var b strings.Builder
	b.WriteString("OVERVIEW: Command line tool for reading and writing Mochi.cards decks and cards.\n\n")
	b.WriteString("USAGE: mochicli [--version] <subcommand>\n\n")
	b.WriteString("OPTIONS:\n")
	writeItem(&b, "-v, --version", "Show the version.")
	writeItem(&b, "-h, --help", "Show help information.")
	b.WriteString("\nSUBCOMMANDS:\n")
	for _, name := range topLevel() {
		writeItem(&b, name, abstractOf(name))
	}
	b.WriteString(conventions)
	return b.String()
}

func groupHelp(path string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "OVERVIEW: %s\n\nUSAGE: mochicli %s <subcommand>\n\nSUBCOMMANDS:\n", abstractOf(path), path)
	depth := len(strings.Fields(path)) + 1
	seen := map[string]bool{}
	for _, c := range commands {
		f := strings.Fields(c.Path)
		if len(f) < depth || strings.Join(f[:depth-1], " ") != path {
			continue
		}
		name := f[depth-1]
		if !seen[name] {
			seen[name] = true
			writeItem(&b, name, abstractOf(path+" "+name))
		}
	}
	fmt.Fprintf(&b, "\n  See 'mochicli help %s <subcommand>' for detailed help.\n", path)
	return b.String()
}

// helpAll is the full reference for every command, for piping to an AI.
func helpAll() string {
	var b strings.Builder
	b.WriteString(rootHelp())
	paths := make([]string, 0, len(commands))
	for _, c := range commands {
		paths = append(paths, c.Path)
	}
	sort.Strings(paths)
	for _, p := range paths {
		c, _ := lookup(strings.Fields(p))
		fmt.Fprintf(&b, "\n%s\nmochicli %s\n%s\n\n%s", strings.Repeat("=", 72), p, strings.Repeat("=", 72), c.help())
	}
	return b.String()
}

func topLevel() []string {
	var names []string
	seen := map[string]bool{}
	for _, c := range commands {
		n := strings.Fields(c.Path)[0]
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	return names
}

func abstractOf(path string) string {
	for _, g := range groups {
		if g.Path == path {
			return g.Abstract
		}
	}
	for _, c := range commands {
		if c.Path == path {
			return c.Abstract
		}
	}
	return ""
}

func versionRun(c *Ctx) error {
	if c.P.Has("json") {
		return output.WriteJSON(c.Stdout, map[string]string{"version": Version, "go": runtime.Version()})
	}
	fmt.Fprintln(c.Stdout, Version)
	return nil
}

const conventions = `
HELP:
  mochicli -h / help           This short overview.
  mochicli help <subcommand>   Detailed help for one command.
  mochicli help all            Full reference for every command (pipe to an AI).
  mochicli --generate-completion-script <shell>   Shell completions (zsh|bash|fish).

OUTPUT FORMATS:
  --format tsv   Tab-separated, no header (default).
  --format csv   Comma-separated, RFC 4180, with header row.
  --format json  Single JSON document on stdout. Errors are JSON too.

  --fields f1,f2   Select fields (comma-separated, or "all").

JSON OUTPUT SHAPES:
  Returns many items -> [{...},{...}]  (empty: [])
  Returns one item   -> {...}
  errors             -> {"error":{"code":"...","message":"..."}} on stdout
  Error codes: usage, not_found, ambiguous, conflict, rate_limited, auth,
  partial, validation, no_cache, api.

CONVENTIONS:
  Exit codes: 0 success, 1 business error, 64 usage error.
  Writes print nothing on stdout on success, except commands that create
  something, which print its id or file name, and batch create, which
  prints one row per card. Notices go to stderr. Every write accepts
  --dry-run and is recorded in the write log before it is sent.
  Decks are addressed by id or path ("SWE/Frontend/Web"; escape "/" in a
  name as "\/"). An ambiguous name fails and lists the candidates.
  Cards are addressed by id only; find ids with "cards search".
  --content reads stdin when omitted. Text options are literal; pass
  --escapes to interpret \n \t \r \\ (off by default for LaTeX).
  Timestamps: ISO 8601 UTC.
  The API key comes from MOCHI_API_KEY or the Keychain (service
  mochi-api-key). It is never printed and never taken as a flag.

CARD CONTENT:
  Markdown. A line containing only "---" separates the sides of a card.
  {{...}} marks a cloze deletion. Attachments are referenced as
  ![](@media/<filename>). Template cards keep their values in fields,
  addressed with --field <field-id>; see "templates show".
`
