// Package cli implements the agent-ledger command line (memory-bank/engineering/cli.md).
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dapi/agent-ledger/internal/adapter"
	_ "github.com/dapi/agent-ledger/internal/adapters/claude"
	_ "github.com/dapi/agent-ledger/internal/adapters/codex"
	_ "github.com/dapi/agent-ledger/internal/adapters/kimi"
	_ "github.com/dapi/agent-ledger/internal/adapters/pi"
	"github.com/dapi/agent-ledger/internal/collector"
	"github.com/dapi/agent-ledger/internal/config"
	"github.com/dapi/agent-ledger/internal/store"
)

// Version is set at build time.
var Version = "dev"

// Exit codes.
const (
	ExitOK      = 0
	ExitError   = 1
	ExitUsage   = 2
	ExitPartial = 3
)

type globals struct {
	config  string
	dsn     string
	host    string
	json    bool
	verbose bool
}

func (g *globals) register(fs *flag.FlagSet) {
	fs.StringVar(&g.config, "config", g.config, "config file (env AGENT_LEDGER_CONFIG)")
	fs.StringVar(&g.dsn, "dsn", g.dsn, "PostgreSQL DSN (env AGENT_LEDGER_DSN)")
	fs.StringVar(&g.host, "host", g.host, "machine name in the ledger (env AGENT_LEDGER_HOST)")
	fs.BoolVar(&g.json, "json", g.json, "machine-readable output")
	fs.BoolVar(&g.verbose, "verbose", g.verbose, "verbose log to stderr")
	fs.BoolVar(&g.verbose, "v", g.verbose, "verbose log to stderr")
}

type app struct {
	g        globals
	periodic bool
	hostSet  bool // --host given on the command line
	cfg      config.Config
	home     string
	stdout   io.Writer
	stderr   io.Writer
}

type usageError struct{ error }

const usage = `agent-ledger — move coding-agent sessions into PostgreSQL

Usage: agent-ledger [global flags] <command> [flags]

Commands:
  version   print the build version
  migrate   create or update the schema
  agents    list adapters and where they look for sessions
  scan      list local sessions and their state (new, changed, stored)
  sync      store new and changed sessions; re-running changes nothing
  verify    check local files against the latest archived bytes
  prune     plan removal of verified old sessions (--yes to apply)
  run       periodically sync, optionally prune with --prune
  search    find sessions by metadata (like ccbox) or by content
  status    coverage per host and agent

Global flags: --config, --dsn, --host, --json, -v/--verbose
`

// Run executes the command line and returns the exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	a := &app{stdout: stdout, stderr: stderr}
	a.g.config = os.Getenv("AGENT_LEDGER_CONFIG")
	root := flag.NewFlagSet("agent-ledger", flag.ContinueOnError)
	root.SetOutput(stderr)
	version := root.Bool("version", false, "print the build version")
	root.Usage = func() { fmt.Fprint(stderr, usage) }
	a.g.register(root)
	if err := root.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}
	root.Visit(func(f *flag.Flag) { a.hostSet = a.hostSet || f.Name == "host" })
	rest := root.Args()
	if *version || (len(rest) == 1 && rest[0] == "version") {
		if a.g.json {
			if err := a.emit(map[string]string{"version": Version}); err != nil {
				return ExitError
			}
		} else {
			fmt.Fprintln(stdout, "agent-ledger", Version)
		}
		return ExitOK
	}
	if len(rest) == 0 {
		fmt.Fprint(stderr, usage)
		return ExitUsage
	}
	cmd, rest := rest[0], rest[1:]
	commands := map[string]func(context.Context, []string) (int, error){
		"migrate": a.migrate,
		"agents":  a.agents,
		"scan":    a.scan,
		"sync":    a.sync,
		"verify":  a.verify,
		"prune":   a.prune,
		"run":     a.run,
		"search":  a.search,
		"status":  a.status,
	}
	run, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", cmd, usage)
		return ExitUsage
	}
	if cmd == "prune" || cmd == "run" || (cmd == "sync" && (runtime.GOOS == "darwin" || runtime.GOOS == "linux")) {
		release, err := lockCollector()
		if err != nil {
			fmt.Fprintln(stderr, err)
			return ExitError
		}
		defer release()
	}
	code, err := run(ctx, rest)
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		var ue usageError
		if errors.As(err, &ue) {
			return ExitUsage
		}
		if code == ExitOK {
			code = ExitError
		}
	}
	return code
}

// flags creates a sub-command flag set that also accepts global flags.
func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(a.stderr)
	a.g.register(fs)
	return fs
}

// setup applies flag → env → config → default precedence.
func (a *app) setup() error {
	// A periodic run keeps the same roots, target and retention policy for
	// every sync/prune pair. Restart it to pick up a new configuration.
	if a.home != "" {
		return nil
	}
	explicit := a.g.config != ""
	path := a.g.config
	if path == "" {
		path = config.DefaultPath()
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	a.home = home
	cfg, err := config.Load(config.Expand(path, home), explicit)
	if err != nil {
		return usageError{fmt.Errorf("config %s: %w", path, err)}
	}
	a.cfg = cfg
	a.g.dsn = firstNonEmpty(a.g.dsn, os.Getenv("AGENT_LEDGER_DSN"), cfg.DSN)
	h, _ := os.Hostname()
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	a.g.host = firstNonEmpty(a.g.host, os.Getenv("AGENT_LEDGER_HOST"), cfg.Host, h)
	return nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

func (a *app) logf(format string, args ...any) {
	if a.g.verbose {
		fmt.Fprintf(a.stderr, format+"\n", args...)
	}
}

func (a *app) emit(v any) error {
	enc := json.NewEncoder(a.stdout)
	if !a.periodic {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

func (a *app) open(ctx context.Context) (*store.Store, error) {
	return store.Open(ctx, a.g.dsn)
}

// sources returns enabled adapters with their roots, filtered by --agent.
func (a *app) sources(only string) ([]collector.Source, error) {
	want := map[string]bool{}
	for _, n := range strings.Split(only, ",") {
		if n = strings.TrimSpace(n); n != "" {
			if _, ok := adapter.Get(n); !ok {
				return nil, usageError{fmt.Errorf("unknown agent %q", n)}
			}
			want[n] = true
		}
	}
	if only != "" && len(want) == 0 {
		return nil, usageError{fmt.Errorf("empty agent selection")}
	}
	env := adapter.Env{Home: a.home, GOOS: runtime.GOOS}
	var out []collector.Source
	for _, ad := range adapter.All() {
		if len(want) > 0 && !want[ad.Name()] {
			continue
		}
		if len(want) == 0 && !a.cfg.Enabled(ad.Name()) {
			continue
		}
		roots := a.cfg.Roots(ad.Name(), a.home)
		if roots == nil {
			roots = ad.DefaultRoots(env)
		}
		out = append(out, collector.Source{Adapter: ad, Roots: roots})
	}
	return out, nil
}

func (a *app) migrate(ctx context.Context, args []string) (int, error) {
	fs := a.flags("migrate")
	if err := fs.Parse(args); err != nil {
		return ExitUsage, nil
	}
	if err := a.setup(); err != nil {
		return ExitUsage, err
	}
	s, err := a.open(ctx)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	applied, err := s.Migrate(ctx)
	if err != nil {
		return ExitError, err
	}
	if a.g.json {
		return ExitOK, a.emit(map[string]any{"applied": applied})
	}
	if len(applied) == 0 {
		fmt.Fprintln(a.stdout, "schema is up to date")
	} else {
		fmt.Fprintf(a.stdout, "applied migrations: %v\n", applied)
	}
	return ExitOK, nil
}

func (a *app) agents(ctx context.Context, args []string) (int, error) {
	fs := a.flags("agents")
	if err := fs.Parse(args); err != nil {
		return ExitUsage, nil
	}
	if err := a.setup(); err != nil {
		return ExitUsage, err
	}
	type root struct {
		Path   string `json:"path"`
		Exists bool   `json:"exists"`
	}
	type row struct {
		Name    string `json:"name"`
		Version int    `json:"version"`
		Enabled bool   `json:"enabled"`
		Roots   []root `json:"roots"`
	}
	env := adapter.Env{Home: a.home, GOOS: runtime.GOOS}
	var rows []row
	for _, ad := range adapter.All() {
		r := row{Name: ad.Name(), Version: ad.Version(), Enabled: a.cfg.Enabled(ad.Name())}
		paths := a.cfg.Roots(ad.Name(), a.home)
		if paths == nil {
			paths = ad.DefaultRoots(env)
		}
		for _, p := range paths {
			_, err := os.Stat(p)
			r.Roots = append(r.Roots, root{Path: p, Exists: err == nil})
		}
		rows = append(rows, r)
	}
	if a.g.json {
		return ExitOK, a.emit(rows)
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tVERSION\tENABLED\tROOT\tEXISTS")
	for _, r := range rows {
		for _, rt := range r.Roots {
			fmt.Fprintf(tw, "%s\t%d\t%v\t%s\t%v\n", r.Name, r.Version, r.Enabled, rt.Path, rt.Exists)
		}
	}
	return ExitOK, tw.Flush()
}

type selection struct {
	agent string
	since string
}

func (sel *selection) register(fs *flag.FlagSet) {
	fs.StringVar(&sel.agent, "agent", "", "comma-separated agents")
	fs.StringVar(&sel.since, "since", "", "only files modified within this age, e.g. 7d")
}

// prepare connects, records the host and builds a collector.
func (a *app) prepare(ctx context.Context, sel selection) (*store.Store, *collector.Collector, []collector.Source, error) {
	if err := a.setup(); err != nil {
		return nil, nil, nil, err
	}
	sources, err := a.sources(sel.agent)
	if err != nil {
		return nil, nil, nil, err
	}
	var since time.Time
	if sel.since != "" {
		cut, err := Cutoff(sel.since, time.Now())
		if err != nil {
			return nil, nil, nil, usageError{err}
		}
		since = cut
	}
	s, err := a.open(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	hostID, err := s.UpsertHost(ctx, a.g.host, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		s.Close()
		return nil, nil, nil, err
	}
	return s, &collector.Collector{Store: s, HostID: hostID, Since: since, ExtractMedia: a.cfg.Storage.ExtractImages}, sources, nil
}

func (a *app) scan(ctx context.Context, args []string) (int, error) {
	fs := a.flags("scan")
	var sel selection
	sel.register(fs)
	if err := fs.Parse(args); err != nil {
		return ExitUsage, nil
	}
	s, c, sources, err := a.prepare(ctx, sel)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	var errs []string
	entries, err := c.Scan(ctx, sources, func(e error) { errs = append(errs, e.Error()) })
	if err != nil {
		return ExitError, err
	}
	var files []collector.FileEntry
	for _, e := range entries {
		files = append(files, e.Files...)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].MTime.After(files[j].MTime) })
	code := ExitOK
	if len(errs) > 0 {
		code = ExitPartial
	}
	if a.g.json {
		return code, a.emit(map[string]any{"files": files, "errors": nonNil(errs)})
	}
	counts := map[string]int{}
	var bytes int64
	tw := tabwriter.NewWriter(a.stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "STATE\tAGENT\tSIZE\tMODIFIED\tPATH")
	for _, f := range files {
		counts[f.State]++
		bytes += f.Size
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", f.State, f.Agent, human(f.Size), f.MTime.Format("2006-01-02 15:04"), f.Path)
	}
	tw.Flush()
	fmt.Fprintf(a.stdout, "\n%d files, %s: %d new, %d changed, %d stored\n", len(files), human(bytes),
		counts[collector.StateNew], counts[collector.StateChanged], counts[collector.StateStored])
	for _, e := range errs {
		fmt.Fprintln(a.stderr, "warning:", e)
	}
	return code, nil
}

func (a *app) sync(ctx context.Context, args []string) (int, error) {
	fs := a.flags("sync")
	var sel selection
	sel.register(fs)
	dry := fs.Bool("dry-run", false, "show what would be stored")
	if err := fs.Parse(args); err != nil {
		return ExitUsage, nil
	}
	s, c, sources, err := a.prepare(ctx, sel)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	var errs []string
	onErr := func(e error) { errs = append(errs, e.Error()) }
	entries, err := c.Scan(ctx, sources, onErr)
	if err != nil {
		return ExitError, err
	}
	var todo []collector.SessionEntry
	for _, e := range entries {
		if e.NeedsSync() {
			todo = append(todo, e)
		}
	}
	if *dry {
		var files []collector.FileEntry
		for _, e := range todo {
			files = append(files, e.Files...)
		}
		if a.g.json {
			return ExitOK, a.emit(map[string]any{"would_sync": files})
		}
		for _, f := range files {
			fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", f.State, f.Agent, f.Path)
		}
		fmt.Fprintf(a.stdout, "%d sessions would be synced\n", len(todo))
		return ExitOK, nil
	}

	runID, err := s.StartRun(ctx, c.HostID, Version, "sync", map[string]any{"agent": sel.agent, "since": sel.since})
	if err != nil {
		return ExitError, err
	}
	c.RunID = runID
	stats := map[string]int64{"seen": int64(len(entries)), "stored": 0, "refreshed": 0, "events": 0, "bytes_added": 0, "failed": 0}
	var results []collector.SyncResult
	for i, e := range todo {
		if ctx.Err() != nil {
			break
		}
		r, err := c.SyncSession(ctx, e)
		if err != nil {
			stats["failed"]++
			onErr(fmt.Errorf("%s %s: %w", e.Source.Adapter.Name(), e.Session.Key, err))
			continue
		}
		stats[r.Action]++
		stats["events"] += int64(r.Events)
		stats["bytes_added"] += r.BytesAdded
		results = append(results, r)
		a.logf("[%d/%d] %s %s %s (%d events)", i+1, len(todo), r.Action, r.Agent, r.Key, r.Events)
	}
	finish, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.FinishRun(finish, runID, stats, errs); err != nil {
		return ExitError, err
	}
	code := ExitOK
	if len(errs) > 0 {
		code = ExitPartial
	}
	if ctx.Err() != nil {
		code = ExitError
	}
	if a.g.json {
		return code, a.emit(map[string]any{"run_id": runID, "stats": stats, "results": results, "errors": nonNil(errs)})
	}
	fmt.Fprintf(a.stdout, "seen %d sessions: stored %d, refreshed %d, failed %d; %d events, %s of new bytes\n",
		stats["seen"], stats["stored"], stats["refreshed"], stats["failed"], stats["events"], human(stats["bytes_added"]))
	for _, e := range errs {
		fmt.Fprintln(a.stderr, "warning:", e)
	}
	return code, ctx.Err()
}

func (a *app) status(ctx context.Context, args []string) (int, error) {
	fs := a.flags("status")
	if err := fs.Parse(args); err != nil {
		return ExitUsage, nil
	}
	if err := a.setup(); err != nil {
		return ExitUsage, err
	}
	s, err := a.open(ctx)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	rows, err := s.Status(ctx)
	if err != nil {
		return ExitError, err
	}
	if a.g.json {
		if rows == nil {
			rows = []store.StatusRow{}
		}
		return ExitOK, a.emit(rows)
	}
	tw := tabwriter.NewWriter(a.stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "HOST\tAGENT\tSESSIONS\tFILES\tSTORED\tPRUNED\tFREED\tLAST SYNC")
	for _, r := range rows {
		last := ""
		if r.LastSync != nil {
			last = r.LastSync.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%s\t%d\t%s\t%s\n", r.Host, r.Agent, r.Sessions, r.Files, human(r.StoredBytes), r.PrunedFiles, human(r.PrunedBytes), last)
	}
	return ExitOK, tw.Flush()
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func human(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
