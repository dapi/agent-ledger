// Package adapter defines the contract every agent adapter implements and the
// shared session model the rest of agent-ledger works with.
package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"sort"
	"sync"
	"time"
)

// Event kinds. They match the timeline kinds of ccbox, plus Meta for records
// an adapter does not classify.
const (
	KindTurn       = "turn"
	KindUser       = "user"
	KindAssistant  = "assistant"
	KindThinking   = "thinking"
	KindToolCall   = "tool_call"
	KindToolOutput = "tool_output"
	KindTokenCount = "token_count"
	KindNote       = "note"
	KindMeta       = "meta"
)

// File roles inside a session.
const (
	RoleMain       = "main"
	RoleSubagent   = "subagent"
	RoleAttachment = "attachment"
	RoleIndex      = "index"
)

// Env describes the machine an adapter runs on.
type Env struct {
	Home string
	GOOS string
}

// SourceFile is one file that belongs to a session.
type SourceFile struct {
	Path string
	Role string
}

// SessionSource is what Discover returns: the agent's key for a session and
// the files that make it up.
type SessionSource struct {
	// Key identifies the session on disk; adapters may refine it to the
	// native session id while parsing.
	Key   string
	Files []SourceFile
}

// SessionInfo is the session-level result of parsing.
type SessionInfo struct {
	NativeID       string
	AgentVersion   string
	Title          string
	Cwd            string
	ProjectPath    string
	GitBranch      string
	GitCommit      string
	GitRemote      string
	Model          string
	ParentNativeID string
	ParentKind     string
	StartedAt      *time.Time
	EndedAt        *time.Time
	InputTokens    int64
	OutputTokens   int64
	TotalTokens    int64
	ToolCalls      int
	ToolErrors     int
	Meta           map[string]any
}

// Event is one step of a session: one record of a source file.
type Event struct {
	FilePath     string
	SourceLineNo int
	TS           *time.Time
	Kind         string
	TurnID       string
	CallID       string
	ToolName     string
	IsError      *bool
	Summary      string
	// Text is the step as plain text (message, arguments, tool output). The
	// store keeps only its first PreviewRunes runes; content search reads Raw.
	// For a record that is not JSON, Text is the whole line and Raw is nil.
	Text string
	// Raw is the record as JSON; the exact bytes always stay in the stored
	// blob.
	Raw json.RawMessage
}

// OpenFunc opens a session file for reading. During sync it reads the disk,
// during reindex it reads the stored blob; adapters must not care which.
type OpenFunc func(path string) (io.ReadCloser, error)

// Parsed is the result of Parse. Events streams the steps; Info is complete
// only after Events has been fully consumed.
type Parsed struct {
	Events iter.Seq2[Event, error]
	Info   func() SessionInfo
}

// Adapter is implemented once per agent in internal/adapters/<agent>.
type Adapter interface {
	// Name is the stable agent id: "codex", "claude", "pi", "kimi".
	Name() string
	// Version grows when parsing changes; reindex depends on it.
	Version() int
	// DefaultRoots are the directories searched by default on this machine.
	DefaultRoots(env Env) []string
	// Discover finds sessions under roots. A session may span several files.
	Discover(ctx context.Context, roots []string) iter.Seq2[SessionSource, error]
	// Parse streams a session into the shared model. Adapters never write to
	// the database and never delete files.
	Parse(ctx context.Context, src SessionSource, open OpenFunc) Parsed
}

var (
	mu       sync.RWMutex
	registry = map[string]Adapter{}
)

// Register adds an adapter; adapters call it from init.
func Register(a Adapter) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := registry[a.Name()]; dup {
		panic(fmt.Sprintf("adapter %q registered twice", a.Name()))
	}
	registry[a.Name()] = a
}

// Get returns a registered adapter by name.
func Get(name string) (Adapter, bool) {
	mu.RLock()
	defer mu.RUnlock()
	a, ok := registry[name]
	return a, ok
}

// All returns registered adapters sorted by name.
func All() []Adapter {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Adapter, 0, len(registry))
	for _, a := range registry {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}
