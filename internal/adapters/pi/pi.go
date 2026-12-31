// Package pi reads pi coding agent session trees in log order.
package pi

import (
	"context"
	"iter"
	"path/filepath"

	"github.com/dapi/agent-ledger/internal/adapter"
	"github.com/dapi/agent-ledger/internal/adapters/jsonl"
)

type Adapter struct{}

func init() { adapter.Register(Adapter{}) }

func (Adapter) Name() string { return "pi" }

func (Adapter) Version() int { return 1 }

func (Adapter) DefaultRoots(env adapter.Env) []string {
	return []string{filepath.Join(jsonl.Root(env, "PI_CODING_AGENT_DIR", ".pi", "agent"), "sessions")}
}

func (Adapter) Discover(ctx context.Context, roots []string) iter.Seq2[adapter.SessionSource, error] {
	return jsonl.Discover(ctx, roots, jsonl.IsLog)
}

func (Adapter) Parse(ctx context.Context, src adapter.SessionSource, open adapter.OpenFunc) adapter.Parsed {
	return jsonl.Parse(ctx, src, open, func(o jsonl.Object, i *adapter.SessionInfo, e *adapter.Event) {
		switch o.Str("type") {
		case "session":
			if id := o.Str("id"); id != "" {
				i.NativeID = id
			}
			i.Cwd = o.Str("cwd")
		case "model_change":
			i.Model = o.Str("modelId")
		case "session_info":
			if name := o.Str("name"); name != "" {
				i.Title = name
			}
		case "message":
			m := o.Obj("message")
			if e.TS == nil {
				e.TS = jsonl.Timestamp(m["timestamp"])
			}
			jsonl.Message(m, i, e)
		case "compaction", "branch_summary":
			e.Kind = adapter.KindNote
			e.Text = o.Str("summary")
		case "custom_message":
			e.Kind = adapter.KindNote
			e.Text = jsonl.Text(o["content"])
		}
	})
}
