package adapters_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/dapi/agent-ledger/internal/adapter"
	_ "github.com/dapi/agent-ledger/internal/adapters/claude"
	_ "github.com/dapi/agent-ledger/internal/adapters/kimi"
	_ "github.com/dapi/agent-ledger/internal/adapters/pi"
)

func TestFormats(t *testing.T) {
	for _, name := range []string{"claude", "pi", "kimi"} {
		t.Run(name, func(t *testing.T) {
			a, _ := adapter.Get(name)
			root := filepath.Join(name, "testdata")
			seen := map[string]bool{}
			for src, err := range a.Discover(t.Context(), []string{root, root}) {
				if err != nil {
					t.Fatal(err)
				}
				p := a.Parse(t.Context(), src, func(path string) (io.ReadCloser, error) { return os.Open(path) })
				var kinds []string
				for ev, err := range p.Events {
					if err != nil {
						t.Fatal(err)
					}
					if len(ev.Raw) == 0 || ev.SourceLineNo == 0 {
						t.Fatal("missing source")
					}
					if ev.Kind == adapter.KindToolCall && ev.CallID != "t1" {
						t.Fatal(ev.CallID)
					}
					kinds = append(kinds, ev.Kind)
				}
				i := p.Info()
				if seen[i.NativeID] || i.Title != "Check migrations" || i.StartedAt == nil {
					t.Fatalf("%+v", i)
				}
				seen[i.NativeID] = true
				switch i.NativeID {
				case "legacy":
					if len(src.Files) != 2 || i.ToolCalls != 1 || len(kinds) != 4 {
						t.Fatal(kinds)
					}
				case "trace":
					if len(kinds) != 2 || kinds[1] != adapter.KindAssistant {
						t.Fatal(kinds)
					}
				default:
					if i.NativeID != name+"-demo" || i.ToolCalls != 1 || i.ToolErrors != 1 || i.TotalTokens != 13 {
						t.Fatalf("%+v", i)
					}
				}
			}
			if !seen[name+"-demo"] || name == "kimi" && (!seen["legacy"] || !seen["trace"]) {
				t.Fatal(seen)
			}
		})
	}
}
