// Package codex reads Codex CLI rollout sessions (*.jsonl and *.jsonl.zst).
package codex

import (
	"context"
	"encoding/json"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dapi/agent-ledger/internal/adapter"
)

const summaryRunes = 160

func init() { adapter.Register(Adapter{}) }

// Adapter implements adapter.Adapter for Codex CLI.
type Adapter struct{}

func (Adapter) Name() string { return "codex" }
func (Adapter) Version() int { return 1 }

func (Adapter) DefaultRoots(env adapter.Env) []string {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		home = filepath.Join(env.Home, ".codex")
	}
	return []string{filepath.Join(home, "sessions"), filepath.Join(home, "archived_sessions")}
}

// IsSessionFile reports whether name looks like a Codex rollout log.
func IsSessionFile(name string) bool {
	return strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst")
}

func (Adapter) Discover(ctx context.Context, roots []string) iter.Seq2[adapter.SessionSource, error] {
	return func(yield func(adapter.SessionSource, error) bool) {
		for _, root := range roots {
			if _, err := os.Stat(root); err != nil {
				continue // a missing root is not an error
			}
			stop := false
			err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					if !yield(adapter.SessionSource{}, err) {
						stop = true
						return filepath.SkipAll
					}
					return nil
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if d.IsDir() || !d.Type().IsRegular() || !IsSessionFile(d.Name()) {
					return nil
				}
				src := adapter.SessionSource{Key: path, Files: []adapter.SourceFile{{Path: path, Role: adapter.RoleMain}}}
				if !yield(src, nil) {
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

type record struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

func (a Adapter) Parse(ctx context.Context, src adapter.SessionSource, open adapter.OpenFunc) adapter.Parsed {
	p := &parser{info: adapter.SessionInfo{Meta: map[string]any{}}}
	events := func(yield func(adapter.Event, error) bool) {
		for _, f := range src.Files {
			rc, err := open(f.Path)
			if err != nil {
				yield(adapter.Event{}, err)
				return
			}
			r, err := adapter.Decode(f.Path, rc)
			if err != nil {
				yield(adapter.Event{}, err)
				return
			}
			for line, err := range adapter.Lines(r) {
				if err != nil {
					r.Close()
					yield(adapter.Event{}, err)
					return
				}
				if ctx.Err() != nil {
					r.Close()
					yield(adapter.Event{}, ctx.Err())
					return
				}
				ev := p.event(f.Path, line)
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
		if p.info.NativeID == "" {
			p.info.NativeID = nativeIDFromName(src.Key)
		}
	}
	return adapter.Parsed{Events: events, Info: func() adapter.SessionInfo { return p.info }}
}

var uuidInName = regexp.MustCompile(`([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})`)

func nativeIDFromName(path string) string {
	if m := uuidInName.FindAllString(filepath.Base(path), -1); len(m) > 0 {
		return m[len(m)-1]
	}
	return filepath.Base(path)
}

type parser struct {
	info   adapter.SessionInfo
	turnID string
}

func (p *parser) event(path string, line adapter.Line) adapter.Event {
	ev := adapter.Event{FilePath: path, SourceLineNo: line.No, Kind: adapter.KindMeta, Raw: line.Bytes}
	var rec record
	if err := json.Unmarshal(line.Bytes, &rec); err != nil {
		// Not JSON: keep the text; the exact bytes stay in the blob.
		ev.Raw, ev.Text = nil, string(line.Bytes)
		ev.Summary = adapter.Summarize(ev.Text, summaryRunes)
		return ev
	}
	if t, err := time.Parse(time.RFC3339Nano, rec.Timestamp); err == nil {
		ev.TS = &t
		if p.info.StartedAt == nil {
			p.info.StartedAt = &t
		}
		p.info.EndedAt = &t
	}
	ev.TurnID = p.turnID

	switch rec.Type {
	case "session_meta":
		p.sessionMeta(rec.Payload)
		ev.Summary = "session " + p.info.NativeID
	case "turn_context":
		var tc struct {
			TurnID string `json:"turn_id"`
			Cwd    string `json:"cwd"`
			Model  string `json:"model"`
		}
		_ = json.Unmarshal(rec.Payload, &tc)
		if tc.TurnID != "" {
			p.turnID = tc.TurnID
		}
		if tc.Model != "" {
			p.info.Model = tc.Model
		}
		if p.info.Cwd == "" && tc.Cwd != "" {
			p.info.Cwd, p.info.ProjectPath = tc.Cwd, tc.Cwd
		}
		ev.Kind, ev.TurnID = adapter.KindTurn, p.turnID
		ev.Summary = strings.TrimSpace("turn " + tc.Model)
	case "response_item":
		p.responseItem(rec.Payload, &ev)
	case "event_msg":
		p.eventMsg(rec.Payload, &ev)
	}
	return ev
}

func (p *parser) sessionMeta(payload json.RawMessage) {
	var m struct {
		ID         string `json:"id"`
		Timestamp  string `json:"timestamp"`
		Cwd        string `json:"cwd"`
		CLIVersion string `json:"cli_version"`
		Originator string `json:"originator"`
		Provider   string `json:"model_provider"`
		Source     any    `json:"source"`
		Git        *struct {
			Branch string `json:"branch"`
			Commit string `json:"commit_hash"`
			Remote string `json:"repository_url"`
		} `json:"git"`
	}
	if json.Unmarshal(payload, &m) != nil {
		return
	}
	if p.info.NativeID == "" {
		p.info.NativeID = m.ID
	}
	p.info.AgentVersion = m.CLIVersion
	if m.Cwd != "" {
		p.info.Cwd, p.info.ProjectPath = m.Cwd, m.Cwd
	}
	if t, err := time.Parse(time.RFC3339Nano, m.Timestamp); err == nil {
		p.info.StartedAt = &t
	}
	if m.Git != nil {
		p.info.GitBranch, p.info.GitCommit, p.info.GitRemote = m.Git.Branch, m.Git.Commit, m.Git.Remote
	}
	for k, v := range map[string]any{"originator": m.Originator, "model_provider": m.Provider, "source": m.Source} {
		if v != nil && v != "" {
			p.info.Meta[k] = v
		}
	}
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func joinText(parts []contentPart) string {
	var b strings.Builder
	for _, c := range parts {
		if c.Text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(c.Text)
	}
	return b.String()
}

func (p *parser) responseItem(payload json.RawMessage, ev *adapter.Event) {
	var it struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   []contentPart   `json:"content"`
		Summary   []contentPart   `json:"summary"`
		Name      string          `json:"name"`
		CallID    string          `json:"call_id"`
		Arguments json.RawMessage `json:"arguments"`
		Input     json.RawMessage `json:"input"`
		Output    json.RawMessage `json:"output"`
		Tools     json.RawMessage `json:"tools"`
		Author    string          `json:"author"`
		Recipient string          `json:"recipient"`
	}
	if json.Unmarshal(payload, &it) != nil {
		return
	}
	switch {
	case it.Type == "message":
		ev.Text = joinText(it.Content)
		switch it.Role {
		case "user":
			if IsMetadataPrompt(ev.Text) {
				ev.Kind = adapter.KindNote
			} else {
				ev.Kind = adapter.KindUser
				if p.info.Title == "" {
					p.info.Title = adapter.FirstLine(ev.Text)
				}
			}
		case "assistant":
			ev.Kind = adapter.KindAssistant
		default:
			ev.Kind = adapter.KindNote
		}
	case it.Type == "agent_message":
		// A message between agents of a multi-agent session.
		ev.Kind, ev.Text = adapter.KindNote, joinText(it.Content)
		if it.Author != "" || it.Recipient != "" {
			ev.Text = it.Author + " → " + it.Recipient + ": " + ev.Text
		}
	case it.Type == "reasoning":
		ev.Kind, ev.Text = adapter.KindThinking, joinText(it.Summary)
	case strings.HasSuffix(it.Type, "_output"):
		ev.Kind, ev.CallID = adapter.KindToolOutput, it.CallID
		ev.Text = outputText(it.Output)
		if ev.Text == "" {
			ev.Text = outputText(it.Tools)
		}
		failed := isFailure(ev.Text)
		ev.IsError = &failed
		if failed {
			p.info.ToolErrors++
		}
	case strings.HasSuffix(it.Type, "_call"):
		ev.Kind, ev.CallID, ev.ToolName = adapter.KindToolCall, it.CallID, it.Name
		if ev.ToolName == "" {
			ev.ToolName = strings.TrimSuffix(it.Type, "_call")
		}
		ev.Text = outputText(it.Arguments)
		if ev.Text == "" {
			ev.Text = outputText(it.Input)
		}
		p.info.ToolCalls++
	default:
		return
	}
	ev.Summary = adapter.Summarize(ev.Text, summaryRunes)
	if ev.Kind == adapter.KindToolCall {
		ev.Summary = adapter.Summarize(ev.ToolName+" "+ev.Text, summaryRunes)
	}
}

func outputText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj struct {
		Output string `json:"output"`
	}
	if json.Unmarshal(raw, &obj) == nil && obj.Output != "" {
		return obj.Output
	}
	return string(raw)
}

var exitCode = regexp.MustCompile(`(?m)^(?:Exit code|Process exited with code):?\s*(-?\d+)`)

// isFailure looks for a non-zero exit code in the header of a tool output.
func isFailure(text string) bool {
	head := text
	if len(head) > 512 {
		head = head[:512]
	}
	m := exitCode.FindStringSubmatch(head)
	if m == nil {
		return false
	}
	code, err := strconv.Atoi(m[1])
	return err == nil && code != 0
}

func (p *parser) eventMsg(payload json.RawMessage, ev *adapter.Event) {
	var m struct {
		Type string `json:"type"`
		Info *struct {
			Total struct {
				Input  int64 `json:"input_tokens"`
				Output int64 `json:"output_tokens"`
				Total  int64 `json:"total_tokens"`
			} `json:"total_token_usage"`
		} `json:"info"`
	}
	if json.Unmarshal(payload, &m) != nil || m.Type != "token_count" {
		return
	}
	ev.Kind = adapter.KindTokenCount
	if m.Info != nil {
		p.info.InputTokens, p.info.OutputTokens, p.info.TotalTokens = m.Info.Total.Input, m.Info.Total.Output, m.Info.Total.Total
		ev.Summary = "tokens " + strconv.FormatInt(m.Info.Total.Total, 10)
	}
}

// IsMetadataPrompt matches injected context that is not a user request; the
// rules follow ccbox so titles agree.
func IsMetadataPrompt(text string) bool {
	t := strings.TrimLeft(text, " \t\r\n")
	return strings.HasPrefix(t, "# AGENTS.md instructions") ||
		strings.HasPrefix(t, "<environment_context>") ||
		strings.HasPrefix(t, "<INSTRUCTIONS>") ||
		(strings.HasPrefix(t, "<skill>") && strings.Contains(t, "</skill>")) ||
		(strings.HasPrefix(t, "<turn_aborted>") && strings.Contains(t, "</turn_aborted>"))
}
