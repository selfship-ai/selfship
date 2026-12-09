package mcp

import (
	"log/slog"
	"sort"
	"strings"
	"testing"

	mcpserver "github.com/mark3labs/mcp-go/server"
)

func TestRegisteredTools(t *testing.T) {
	srv := mcpserver.NewMCPServer("selfship", "test", mcpserver.WithToolCapabilities(true))
	New("127.0.0.1:0", slog.Default()).registerTools(srv)

	var names []string
	for name := range srv.ListTools() {
		names = append(names, name)
	}
	sort.Strings(names)
	if got, want := strings.Join(names, ","), "echo,get_messages,list_sessions,ping"; got != want {
		t.Fatalf("tools = %s, want %s", got, want)
	}
}
