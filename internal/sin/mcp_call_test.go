package sin

// The debug door: one tool call with no model, proved against the fake server
// and the refusals a shell must be able to trust.

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// mcpCallConfig is one fake server in the selection and nothing else.
func mcpCallConfig(t *testing.T, mode string) MCPConfig {
	t.Helper()
	mcpStdioHome(t)
	s := mcpHelperServer(t, mode)
	return MCPConfig{File: "mcp.json", Servers: []MCPServer{s}}
}

// TestMCPCallPrintsTheText proves the door prints what the tool returned and
// exits zero, with no key anywhere.
func TestMCPCallPrintsTheText(t *testing.T) {
	m := mcpCallConfig(t, "toolsurface")
	var out bytes.Buffer
	if err := MCPCall(context.Background(), &out, m, "fake", "read_thing", `{"id":"7"}`); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got := out.String(); got != "read 7\n" {
		t.Errorf("stdout = %q, want the text and one newline", got)
	}
}

// TestMCPCallImageIsANote proves an image reaches stdout as the one-line note,
// the same shape the model sees.
func TestMCPCallImageIsANote(t *testing.T) {
	m := mcpCallConfig(t, "toolsurface")
	var out bytes.Buffer
	if err := MCPCall(context.Background(), &out, m, "fake", "image", `{}`); err != nil {
		t.Fatalf("call: %v", err)
	}
	if got := out.String(); got != "[image: image/png]\n" {
		t.Errorf("stdout = %q", got)
	}
}

// TestMCPCallIsErrorExitsNonZero proves a tool's own refusal prints its text and
// is an error, so a shell test sees a failing exit code.
func TestMCPCallIsErrorExitsNonZero(t *testing.T) {
	m := mcpCallConfig(t, "toolsurface")
	var out bytes.Buffer
	err := MCPCall(context.Background(), &out, m, "fake", "fail", `{}`)
	if err == nil {
		t.Fatal("call = nil, want an error")
	}
	if !strings.Contains(err.Error(), "isError") {
		t.Errorf("error = %v, want isError named", err)
	}
	if got := out.String(); got != "the tool refused\n" {
		t.Errorf("stdout = %q, want the text before the refusal", got)
	}
}

// TestMCPCallRefusals proves the refusals that never dial: an unknown server, a
// disabled one and arguments that are not JSON.
func TestMCPCallRefusals(t *testing.T) {
	disabled := mcpHelperServer(t, "toolsurface")
	disabled.Enabled = false
	m := MCPConfig{File: "mcp.json", Servers: []MCPServer{disabled}}
	cases := []struct {
		name   string
		server string
		args   string
		want   string
	}{
		{"unknown server", "ghost", "{}", "ghost"},
		{"disabled server", "fake", "{}", "disabled"},
		{"bad JSON", "fake", "{not json", "not valid JSON"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := MCPCall(context.Background(), &out, m, tc.server, "read_thing", tc.args)
			if err == nil {
				t.Fatal("call = nil, want a refusal")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %q", err, tc.want)
			}
			if out.Len() != 0 {
				t.Errorf("stdout = %q, want nothing", out.String())
			}
		})
	}
}

// TestMCPCallTransportFailure proves a server that will not start is an error
// naming the server, not a hang and not a zero exit.
func TestMCPCallTransportFailure(t *testing.T) {
	mcpStdioHome(t)
	m := MCPConfig{File: "mcp.json", Servers: []MCPServer{{
		Name:    "broken",
		Enabled: true,
		Command: filepath.Join(t.TempDir(), "no-such-command"),
	}}}
	var out bytes.Buffer
	err := MCPCall(context.Background(), &out, m, "broken", "read_thing", "{}")
	if err == nil {
		t.Fatal("call = nil, want a transport failure")
	}
	if !strings.Contains(err.Error(), "broken") {
		t.Errorf("error %q does not name the server", err)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", out.String())
	}
}

// TestMCPCallLeavesNoProcess proves the door reaps the server it started,
// including one that ignores stdin end and SIGTERM.
func TestMCPCallLeavesNoProcess(t *testing.T) {
	mcpStdioHome(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	s := mcpHelperServer(t, "stubborn")
	s.Env["SIN_MCP_HELPER_PID"] = pidFile
	// The stubborn child answers initialize and then never answers the call, so
	// the call ends on the server's timeout.
	s.Timeout = 200 * time.Millisecond
	m := MCPConfig{File: "mcp.json", Servers: []MCPServer{s}}
	var out bytes.Buffer
	err := MCPCall(context.Background(), &out, m, "fake", "read_thing", "{}")
	if err == nil {
		t.Fatal("call = nil, want a timeout")
	}
	pid := readMCPHelperPID(t, pidFile)
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Errorf("pid %d survives the door: %v", pid, err)
	}
}
