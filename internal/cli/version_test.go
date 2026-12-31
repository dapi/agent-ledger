package cli

import (
	"bytes"
	"testing"
)

func TestVersionWithoutConfig(t *testing.T) {
	t.Setenv("AGENT_LEDGER_CONFIG", t.TempDir()+"/absent")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--version"}, "agent-ledger " + Version + "\n"},
		{[]string{"version"}, "agent-ledger " + Version + "\n"},
		{[]string{"--json", "version"}, "{\n  \"version\": \"" + Version + "\"\n}\n"},
	} {
		var out, stderr bytes.Buffer
		if code := Run(t.Context(), tc.args, &out, &stderr); code != 0 || out.String() != tc.want {
			t.Fatalf("%v: %d %q %s", tc.args, code, out.String(), stderr.String())
		}
	}
}
