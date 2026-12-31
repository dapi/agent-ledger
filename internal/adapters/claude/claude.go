// Package claude reads Claude Code project logs, including subagents.
package claude

import (
	"context"
	"iter"
	"path/filepath"
	"strings"

	"github.com/dapi/agent-ledger/internal/adapter"
	"github.com/dapi/agent-ledger/internal/adapters/jsonl"
)

type Adapter struct{}

func init() { adapter.Register(Adapter{}) }

func (Adapter) Name() string { return "claude" }

func (Adapter) Version() int { return 1 }

func (Adapter) DefaultRoots(env adapter.Env) []string {
	return []string{filepath.Join(jsonl.Root(env, "CLAUDE_CONFIG_DIR", ".claude"), "projects")}
}

func (Adapter) Discover(ctx context.Context, roots []string) iter.Seq2[adapter.SessionSource, error] {
	return jsonl.Discover(ctx, roots, jsonl.IsLog)
}

func (Adapter) Parse(ctx context.Context, src adapter.SessionSource, open adapter.OpenFunc) adapter.Parsed {
	return jsonl.Parse(ctx, src, open, func(o jsonl.Object, i *adapter.SessionInfo, e *adapter.Event) {
		if id := o.Str("sessionId"); id != "" {
			i.NativeID = id
			if name := filepath.Base(src.Key); strings.HasPrefix(name, "agent-") {
				i.ParentNativeID = id
				i.NativeID = id + "/" + strings.TrimSuffix(name, ".jsonl")
			}
		}
		if s := o.Str("cwd"); s != "" {
			i.Cwd = s
		}
		if s := o.Str("version"); s != "" {
			i.AgentVersion = s
		}
		if s := o.Str("gitBranch"); s != "" {
			i.GitBranch = s
		}
		switch o.Str("type") {
		case "user", "assistant":
			m := o.Obj("message")
			if m != nil {
				if m.Str("role") == "" {
					m["role"] = o.Str("type")
				}
				jsonl.Message(m, i, e)
			}
		case "custom-title":
			i.Title = o.Str("customTitle")
		case "summary":
			e.Kind = adapter.KindNote
			e.Text = o.Str("summary")
		}
	})
}
