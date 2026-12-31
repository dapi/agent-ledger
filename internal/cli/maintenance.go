package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/dapi/agent-ledger/internal/pruner"
)

type retention struct{ age, idle string }

func (r retention) cutoff(a *app, now time.Time) (time.Time, error) {
	age, err := Cutoff(firstNonEmpty(r.age, a.cfg.Prune.OlderThan, "1mo"), now)
	if err != nil {
		return time.Time{}, usageError{err}
	}
	idle, err := Cutoff(firstNonEmpty(r.idle, a.cfg.Prune.MinIdle, "24h"), now)
	if err != nil {
		return time.Time{}, usageError{err}
	}
	if idle.Before(age) {
		return idle, nil
	}
	return age, nil
}

func (a *app) verify(ctx context.Context, args []string) (int, error) {
	return a.maintain(ctx, args, false)
}

func (a *app) prune(ctx context.Context, args []string) (int, error) {
	return a.maintain(ctx, args, true)
}

func (a *app) maintain(ctx context.Context, args []string, prune bool) (int, error) {
	name := "verify"
	if prune {
		name = "prune"
	}
	fs := a.flags(name)
	var sel selection
	var r retention
	var yes, dry bool
	fs.StringVar(&sel.agent, "agent", "", "comma-separated agents")
	if prune {
		fs.StringVar(&r.age, "older-than", "", "minimum file age (default 1mo)")
		fs.StringVar(&r.idle, "min-idle", "", "minimum idle time (default 24h)")
		fs.BoolVar(&yes, "yes", false, "remove verified files")
		fs.BoolVar(&dry, "dry-run", false, "plan only, even with --yes")
	}
	if fs.Parse(args) != nil || fs.NArg() != 0 {
		return ExitUsage, nil
	}
	var cutoff time.Time
	if prune {
		if err := a.setup(); err != nil {
			return ExitUsage, err
		}
		var err error
		cutoff, err = r.cutoff(a, time.Now())
		if err != nil {
			return ExitUsage, err
		}
	}
	s, c, sources, err := a.prepare(ctx, sel)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	apply := prune && yes && !dry
	c.RunID, err = s.StartRun(ctx, c.HostID, Version, name, map[string]any{"agent": sel.agent, "apply": apply, "cutoff": cutoff})
	if err != nil {
		return ExitError, err
	}
	var errs []string
	entries, err := c.Scan(ctx, sources, func(e error) { errs = append(errs, e.Error()) })
	stats := map[string]int64{}
	type result struct {
		Agent  string `json:"agent"`
		Path   string `json:"path"`
		Action string `json:"action"`
	}
	results := []result{}
	for _, e := range entries {
		if err != nil || ctx.Err() != nil {
			break
		}
		action, problem := pruner.Process(ctx, c, e, cutoff, apply)
		if problem != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", e.Session.Key, problem))
		}
		for _, f := range e.Files {
			stats[action]++
			if action == "pruned" || action == "would_prune" {
				stats["bytes"] += f.Size
			}
			if a.g.json {
				results = append(results, result{f.Agent, f.Path, action})
			} else if action != "recent" || a.g.verbose {
				fmt.Fprintf(a.stdout, "%s\t%s\t%s\n", action, f.Agent, f.Path)
			}
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		errs = append(errs, err.Error())
	}
	finish, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if e := s.FinishRun(finish, c.RunID, stats, errs); e != nil {
		return ExitError, e
	}
	if err != nil {
		return ExitError, err
	}
	code := ExitOK
	if len(errs) > 0 {
		code = ExitPartial
	}
	if a.g.json {
		return code, a.emit(map[string]any{"command": name, "results": results, "stats": stats, "errors": nonNil(errs)})
	}
	for _, msg := range errs {
		fmt.Fprintln(a.stderr, "warning:", msg)
	}
	fmt.Fprintf(a.stdout, "%s: %v\n", name, stats)
	return code, nil
}

// Each iteration creates a fresh connection, so a temporary outage does not
// require restarting the service. Never prune after a partial or failed sync.
func (a *app) run(ctx context.Context, args []string) (int, error) {
	fs := a.flags("run")
	interval := fs.Duration("interval", time.Hour, "delay after each cycle")
	agent := fs.String("agent", "", "comma-separated agents")
	prune := fs.Bool("prune", false, "also remove verified old files after successful sync")
	if fs.Parse(args) != nil || fs.NArg() != 0 || *interval <= 0 {
		return ExitUsage, fmt.Errorf("expected run [--interval 1h] [--agent names] [--prune]")
	}
	if err := a.setup(); err != nil {
		return ExitUsage, err
	}
	if a.g.dsn == "" {
		return ExitUsage, fmt.Errorf("database DSN required")
	}
	if _, err := a.sources(*agent); err != nil {
		return ExitUsage, err
	}
	if *prune {
		if _, err := (retention{}).cutoff(a, time.Now()); err != nil {
			return ExitUsage, err
		}
	}
	a.periodic = true
	for ctx.Err() == nil {
		cycle := *a
		code, err := cycle.sync(ctx, []string{"--agent", *agent})
		if code == ExitOK && err == nil && *prune && ctx.Err() == nil {
			code, err = cycle.prune(ctx, []string{"--agent", *agent, "--yes"})
		}
		if ctx.Err() != nil {
			break
		}
		if code == ExitUsage {
			return code, err
		}
		if err != nil {
			fmt.Fprintln(a.stderr, "cycle:", err)
		}
		select {
		case <-ctx.Done():
			return ExitOK, nil
		case <-time.After(*interval):
		}
	}
	return ExitOK, nil
}
