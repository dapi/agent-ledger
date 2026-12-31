// Package jsonl shares streaming and message decoding across JSONL adapters.
package jsonl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dapi/agent-ledger/internal/adapter"
)

type Object map[string]any

func (o Object) Str(k string) string { v, _ := o[k].(string); return v }

func (o Object) Num(k string) int64 { v, _ := o[k].(float64); return int64(v) }

func (o Object) Obj(k string) Object { return AsObject(o[k]) }

func AsObject(v any) Object { m, _ := v.(map[string]any); return m }

func Text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var parts []string
		for _, item := range x {
			if s := Text(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, "\n")
	case map[string]any:
		for _, k := range []string{"text", "thinking", "think", "content", "output", "message"} {
			if s := Text(x[k]); s != "" {
				return s
			}
		}
	}
	return ""
}

func Timestamp(v any) *time.Time {
	var t time.Time
	switch x := v.(type) {
	case string:
		var err error
		t, err = time.Parse(time.RFC3339Nano, x)
		if err != nil {
			return nil
		}
	case float64:
		if x > 1e11 {
			t = time.UnixMilli(int64(x))
		} else {
			t = time.Unix(int64(x), int64((x-float64(int64(x)))*1e9))
		}
	default:
		return nil
	}
	return &t
}

func Root(env adapter.Env, key string, defaults ...string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return filepath.Join(append([]string{env.Home}, defaults...)...)
}

func Discover(ctx context.Context, roots []string, match func(string) bool) iter.Seq2[adapter.SessionSource, error] {
	return func(yield func(adapter.SessionSource, error) bool) {
		seen := map[string]bool{}
		for _, root := range roots {
			stop := false
			err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					if path == root && errors.Is(err, fs.ErrNotExist) {
						return nil
					}
					if !yield(adapter.SessionSource{}, err) {
						stop = true
						return filepath.SkipAll
					}
					return nil
				}
				if d.IsDir() && strings.HasPrefix(d.Name(), ".agent-ledger-prune-") {
					if !yield(adapter.SessionSource{}, fmt.Errorf("check interrupted prune in %s", path)) {
						stop = true
						return filepath.SkipAll
					}
					return filepath.SkipDir
				}
				if !d.Type().IsRegular() || seen[path] || !match(path) {
					return nil
				}
				seen[path] = true
				if !yield(adapter.SessionSource{Key: path, Files: []adapter.SourceFile{{Path: path, Role: adapter.RoleMain}}}, nil) {
					stop = true
					return filepath.SkipAll
				}
				return nil
			})
			if stop {
				return
			}
			if err != nil && !yield(adapter.SessionSource{}, err) {
				return
			}
		}
	}
}

func IsLog(path string) bool { return strings.HasSuffix(path, ".jsonl") }

type Decode func(Object, *adapter.SessionInfo, *adapter.Event)

func Parse(ctx context.Context, src adapter.SessionSource, open adapter.OpenFunc, decode Decode) adapter.Parsed {
	info := adapter.SessionInfo{NativeID: strings.TrimSuffix(filepath.Base(src.Key), ".jsonl")}
	events := func(yield func(adapter.Event, error) bool) {
		for _, f := range src.Files {
			r, err := open(f.Path)
			if err != nil {
				yield(adapter.Event{}, err)
				return
			}
			for line, err := range adapter.Lines(r) {
				if err == nil {
					err = ctx.Err()
				}
				if err != nil {
					r.Close()
					yield(adapter.Event{}, err)
					return
				}
				var o Object
				if json.Unmarshal(line.Bytes, &o) != nil || o == nil {
					r.Close()
					yield(adapter.Event{}, fmt.Errorf("invalid JSON object at line %d", line.No))
					return
				}
				ev := adapter.Event{FilePath: f.Path, SourceLineNo: line.No, Raw: line.Bytes, Kind: adapter.KindMeta, TS: Timestamp(o["timestamp"])}
				decode(o, &info, &ev)
				if ev.TS != nil {
					if info.StartedAt == nil || ev.TS.Before(*info.StartedAt) {
						info.StartedAt = ev.TS
					}
					if info.EndedAt == nil || ev.TS.After(*info.EndedAt) {
						info.EndedAt = ev.TS
					}
				}
				if info.Title == "" && ev.Kind == adapter.KindUser {
					info.Title = adapter.Summarize(ev.Text, 160)
				}
				ev.Summary = adapter.Summarize(ev.Text, 160)
				if !yield(ev, nil) {
					r.Close()
					return
				}
			}
			if err := r.Close(); err != nil {
				yield(adapter.Event{}, err)
				return
			}
		}
		info.ProjectPath = info.Cwd
		info.TotalTokens = info.InputTokens + info.OutputTokens
	}
	return adapter.Parsed{Events: events, Info: func() adapter.SessionInfo { return info }}
}

func Call(info *adapter.SessionInfo, ev *adapter.Event, id, name string, args any) {
	info.ToolCalls++
	if ev.Kind == adapter.KindToolCall {
		return
	}
	ev.Kind, ev.CallID, ev.ToolName = adapter.KindToolCall, id, name
	if s, ok := args.(string); ok {
		ev.Text = s
	} else if args != nil {
		b, _ := json.Marshal(args)
		ev.Text = string(b)
	}
}

func Result(info *adapter.SessionInfo, ev *adapter.Event, id string, failed bool, text string) {
	if failed {
		info.ToolErrors++
	}
	if ev.Kind == adapter.KindToolOutput && ev.IsError != nil && *ev.IsError {
		return
	}
	ev.Kind, ev.CallID, ev.IsError, ev.Text = adapter.KindToolOutput, id, &failed, text
}

// Message keeps one event per source line, including the complete raw array.
func Message(m Object, info *adapter.SessionInfo, ev *adapter.Event) {
	if model := m.Str("model"); model != "" {
		info.Model = model
	}
	ev.Text = Text(m["content"])
	switch m.Str("role") {
	case "assistant":
		ev.Kind = adapter.KindAssistant
	case "user":
		ev.Kind = adapter.KindUser
	case "toolResult", "tool":
		id := m.Str("toolCallId")
		if id == "" {
			id = m.Str("tool_call_id")
		}
		ev.ToolName = m.Str("toolName")
		Result(info, ev, id, m["isError"] == true || m["is_error"] == true, ev.Text)
		return
	case "system", "custom", "bashExecution":
		ev.Kind = adapter.KindNote
	}
	usage := m.Obj("usage")
	info.InputTokens += usage.Num("input") + usage.Num("input_tokens")
	info.OutputTokens += usage.Num("output") + usage.Num("output_tokens")
	blocks, _ := m["content"].([]any)
	for _, v := range blocks {
		b := AsObject(v)
		switch b.Str("type") {
		case "thinking", "think":
			if len(blocks) == 1 {
				ev.Kind = adapter.KindThinking
			}
		case "tool_use":
			Call(info, ev, b.Str("id"), b.Str("name"), b["input"])
		case "toolCall":
			Call(info, ev, b.Str("id"), b.Str("name"), b["arguments"])
		case "tool_result":
			Result(info, ev, b.Str("tool_use_id"), b["is_error"] == true, Text(b["content"]))
		}
	}
	calls, _ := m["tool_calls"].([]any)
	for _, v := range calls {
		b := AsObject(v)
		fn := b.Obj("function")
		Call(info, ev, b.Str("id"), fn.Str("name"), fn["arguments"])
	}
}
