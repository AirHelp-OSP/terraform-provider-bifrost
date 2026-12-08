package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// mcpAPIKeys records every X-Api-Key value the test MCP server received, to
// prove Bifrost forwards the configured header rather than a redacted copy.
var mcpAPIKeys sync.Map

// startMCPServer serves a streamable-HTTP MCP server with the tools "echo"
// and "add" on a local port, which the Bifrost container reaches through
// testcontainers host port forwarding.
func startMCPServer() (int, func(), error) {
	s := server.NewMCPServer("bifrost-e2e", "1.0.0", server.WithToolCapabilities(false))
	for _, name := range []string{"echo", "add"} {
		s.AddTool(mcp.NewTool(name, mcp.WithDescription("e2e test tool "+name)),
			func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return mcp.NewToolResultText("ok"), nil
			})
	}
	streamable := server.NewStreamableHTTPServer(s)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if v := r.Header.Get("X-Api-Key"); v != "" {
			mcpAPIKeys.Store(v, true)
		}
		streamable.ServeHTTP(w, r)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, nil, fmt.Errorf("listen: %w", err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = srv.Close() }, nil
}

func mcpServerSawAPIKey(v string) bool {
	_, ok := mcpAPIKeys.Load(v)
	return ok
}
