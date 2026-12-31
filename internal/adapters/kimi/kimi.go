// Package kimi supports Kimi CLI contexts and Kimi Code wire events.
package kimi

import (
	"context"
	"iter"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dapi/agent-ledger/internal/adapter"
	"github.com/dapi/agent-ledger/internal/adapters/jsonl"
)

type Adapter struct{}

func init() { adapter.Register(Adapter{}) }

func (Adapter) Name() string { return "kimi" }

func (Adapter) Version() int { return 1 }

func (Adapter) DefaultRoots(env adapter.Env) []string {
	return []string{
		filepath.Join(jsonl.Root(env, "KIMI_SHARE_DIR", ".kimi"), "sessions"),
		filepath.Join(jsonl.Root(env, "KIMI_CODE_HOME", ".kimi-code"), "sessions"),
	}
}

var legacy = regexp.MustCompile("(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}[.]jsonl$")

func (Adapter) Discover(ctx context.Context, roots []string) iter.Seq2[adapter.SessionSource, error] {
	return func(yield func(adapter.SessionSource, error) bool) {
		groups := map[string]*adapter.SessionSource{}
		var order []string
		for src, err := range jsonl.Discover(ctx, roots, jsonl.IsLog) {
			if err != nil {
				if !yield(src, err) {
					return
				}
				continue
			}
			name := filepath.Base(src.Key)
			if legacy.MatchString(name) {
				if !yield(src, nil) {
					return
				}
				continue
			}
			if name != "context.jsonl" && name != "wire.jsonl" {
				continue
			}
			dir := filepath.Dir(src.Key)
			if groups[dir] == nil {
				groups[dir] = &adapter.SessionSource{Key: dir}
				order = append(order, dir)
			}
			g := groups[dir]
			g.Files = append(g.Files, src.Files[0])
		}
		for _, dir := range order {
			g := groups[dir]
			if len(g.Files) > 1 {
				g.Files[1].Role = adapter.RoleAttachment
			}
			if !yield(*g, nil) {
				return
			}
		}
	}
}

func (Adapter) Parse(ctx context.Context, src adapter.SessionSource, open adapter.OpenFunc) adapter.Parsed {
	parent := filepath.Dir(src.Key)
	return jsonl.Parse(ctx, src, open, func(o jsonl.Object, i *adapter.SessionInfo, e *adapter.Event) {
		if filepath.Base(parent) == "agents" || filepath.Base(parent) == "subagents" {
			id := filepath.Base(filepath.Dir(parent))
			i.NativeID = id
			if filepath.Base(src.Key) != "main" {
				i.ParentNativeID = id
				i.NativeID += "/" + filepath.Base(src.Key)
			}
		}
		if filepath.Base(e.FilePath) != "wire.jsonl" {
			jsonl.Message(o, i, e)
			return
		}
		if m := o.Obj("message"); m != nil {
			// Older CLI writes both a context and a wire trace of the same turns.
			// Retain the trace for timestamps and replay without indexing duplicates.
			if len(src.Files) == 1 {
				wire(m, i, e)
			}
			return
		}
		e.TS = jsonl.Timestamp(o["time"])
		e.TurnID = o.Str("turnId")
		switch o.Str("type") {
		case "metadata":
			e.TS = jsonl.Timestamp(o["created_at"])
		case "profile.bind":
			i.Model = o.Str("modelAlias")
		case "turn.prompt":
			e.Kind = adapter.KindUser
			e.Text = jsonl.Text(o["input"])
		case "usage.record":
			u := o.Obj("usage")
			i.InputTokens += u.Num("inputOther") + u.Num("inputCacheRead") + u.Num("inputCacheCreation")
			i.OutputTokens += u.Num("output")
			e.Kind = adapter.KindTokenCount
		case "context.append_loop_event":
			v := o.Obj("event")
			e.TurnID = v.Str("turnId")
			switch v.Str("type") {
			case "content.part":
				part(v.Obj("part"), e)
			case "tool.call":
				jsonl.Call(i, e, v.Str("toolCallId"), v.Str("name"), v["args"])
			case "tool.result":
				r := v.Obj("result")
				jsonl.Result(i, e, v.Str("toolCallId"), r["isError"] == true || r["error"] != nil, jsonl.Text(r["output"]))
			}
		}
	})
}

func part(v jsonl.Object, e *adapter.Event) {
	e.Kind = adapter.KindAssistant
	if strings.HasPrefix(v.Str("type"), "think") {
		e.Kind = adapter.KindThinking
	}
	e.Text = jsonl.Text(map[string]any(v))
}

func wire(m jsonl.Object, i *adapter.SessionInfo, e *adapter.Event) {
	p := m.Obj("payload")
	switch m.Str("type") {
	case "TurnBegin":
		e.Kind = adapter.KindUser
		e.Text = jsonl.Text(p["user_input"])
	case "ContentPart":
		part(p, e)
	case "ToolCall":
		fn := p.Obj("function")
		jsonl.Call(i, e, p.Str("id"), fn.Str("name"), fn["arguments"])
	case "ToolResult":
		r := p.Obj("return_value")
		jsonl.Result(i, e, p.Str("tool_call_id"), r["is_error"] == true, jsonl.Text(r["output"]))
	}
}
