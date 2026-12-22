package cli

import (
	"context"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/dapi/agent-ledger/internal/store"
)

// parseInterleaved parses flags that may come before or after positional
// arguments, which the standard flag package stops at.
func parseInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func (a *app) search(ctx context.Context, args []string) (int, error) {
	fs := a.flags("search")
	var p store.SearchParams
	fs.StringVar(&p.Content, "text", "", `full-text query over step contents: words, "a phrase", -word, or`)
	fs.StringVar(&p.Contains, "substring", "", "case-insensitive substring of step contents (slow without other filters)")
	fs.StringVar(&p.Agent, "agent", "", "only this agent")
	fs.StringVar(&p.Project, "project", "", "substring of the project path")
	fs.BoolVar(&p.ErrorsOnly, "errors-only", false, "only sessions with failed tool calls")
	fs.IntVar(&p.Limit, "limit", 20, "maximum sessions")
	fs.IntVar(&p.Offset, "offset", 0, "skip this many sessions")
	pos, err := parseInterleaved(fs, args)
	if err != nil {
		return ExitUsage, nil
	}
	fs.Visit(func(f *flag.Flag) { a.hostSet = a.hostSet || f.Name == "host" })
	if len(pos) > 1 {
		return ExitUsage, usageError{fmt.Errorf("search takes one query, got %d; quote it", len(pos))}
	}
	if len(pos) == 1 {
		p.Query = pos[0]
	}
	if p.Limit < 1 || p.Offset < 0 {
		return ExitUsage, usageError{fmt.Errorf("--limit must be positive and --offset not negative")}
	}
	if err := a.setup(); err != nil {
		return ExitUsage, err
	}
	// --host is also the name this machine writes under; as a filter it
	// applies only when given explicitly.
	if a.hostSet {
		p.Host = a.g.host
	}
	s, err := a.open(ctx)
	if err != nil {
		return ExitError, err
	}
	defer s.Close()
	hits, err := s.Search(ctx, p)
	if err != nil {
		return ExitError, err
	}
	if a.g.json {
		return ExitOK, a.emit(hits)
	}
	byContent := p.Content != "" || p.Contains != ""
	tw := tabwriter.NewWriter(a.stdout, 0, 2, 2, ' ', 0)
	if byContent {
		fmt.Fprintln(tw, "LAST EVENT\tAGENT\tHOST\tHITS\tSIZE\tLOCAL\tTITLE")
	} else {
		fmt.Fprintln(tw, "LAST EVENT\tAGENT\tHOST\tSIZE\tLOCAL\tTITLE")
	}
	for _, h := range hits {
		last, size, local, title := "", "", "", h.NativeID
		if h.LastEventAt != nil {
			last = h.LastEventAt.Local().Format("2006-01-02 15:04")
		}
		if h.SizeBytes != nil {
			size = human(*h.SizeBytes)
		}
		if h.LocalState != nil {
			local = *h.LocalState
		}
		if h.Title != nil && *h.Title != "" {
			title = oneLine(*h.Title, 80)
		}
		if byContent {
			var n int64
			if h.Hits != nil {
				n = *h.Hits
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n", last, h.Agent, h.Host, n, size, local, title)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", last, h.Agent, h.Host, size, local, title)
		}
	}
	if err := tw.Flush(); err != nil {
		return ExitError, err
	}
	if byContent {
		for _, h := range hits {
			if h.Snippet == nil {
				continue
			}
			fmt.Fprintf(a.stdout, "\n%s %s #%d\n  %s\n", h.Agent, h.NativeID, deref(h.HitSeq), oneLine(*h.Snippet, 240))
		}
	}
	if len(hits) == 0 {
		a.logf("no sessions found")
	}
	return ExitOK, nil
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// escapes are JSON escapes left in strings that hold encoded JSON.
var escapes = strings.NewReplacer(`\n`, " ", `\t`, " ", `\r`, " ")

// oneLine collapses whitespace and cuts s to max runes.
func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(escapes.Replace(s)), " ")
	r := []rune(s)
	if len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}
