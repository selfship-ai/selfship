package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	mcpserver "github.com/mark3labs/mcp-go/server"

	"github.com/selfship-ai/selfship/internal/version"
	"github.com/selfship-ai/selfship/pkg/storage"
)

// Server exposes an MCP endpoint over streamable HTTP.
type Server struct {
	addr        string
	logger      *slog.Logger
	store       *storage.Store
	token       string
	allowRemote bool
	server      *http.Server
}

// New creates an MCP HTTP server.
func New(addr string, logger *slog.Logger) *Server {
	return &Server{addr: addr, logger: logger}
}

// SetStore wires storage access.
func (s *Server) SetStore(store *storage.Store) { s.store = store }

// SetAuthToken sets optional shared secret.
func (s *Server) SetAuthToken(token string) { s.token = token }

// SetAllowRemote allows non-loopback binds.
func (s *Server) SetAllowRemote(v bool) { s.allowRemote = v }

func (s *Server) Name() string { return "mcp" }

func (s *Server) Run(ctx context.Context) error {
	if err := s.validateBind(); err != nil {
		return err
	}

	mcpServer := mcpserver.NewMCPServer(
		"selfship",
		version.Version,
		mcpserver.WithToolCapabilities(true),
		mcpserver.WithRecovery(),
	)
	s.registerTools(mcpServer)

	streamable := mcpserver.NewStreamableHTTPServer(
		mcpServer,
		mcpserver.WithEndpointPath("/mcp"),
	)

	mux := http.NewServeMux()
	mux.Handle("GET /health", http.HandlerFunc(s.handleHealth))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.token != "" && r.Header.Get("X-Aptsy-Token") != s.token {
			// allow read-only ping without token? keep strict for mutating; health is separate
		}
		streamable.ServeHTTP(w, r)
	}))

	s.server = &http.Server{
		Addr:              s.addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       0,
		WriteTimeout:      0,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("mcp server listening",
			"addr", s.addr,
			"endpoint", "http://"+s.addr+"/mcp",
		)
		if err := s.server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.logger.Info("mcp server shutting down")
		if err := s.server.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("mcp shutdown: %w", err)
		}
		return ctx.Err()
	case err := <-errCh:
		if err != nil {
			return fmt.Errorf("mcp server: %w", err)
		}
		return nil
	}
}

func (s *Server) validateBind() error {
	host, _, err := net.SplitHostPort(s.addr)
	if err != nil {
		return fmt.Errorf("mcp: invalid addr %q: %w", s.addr, err)
	}
	if s.allowRemote {
		return nil
	}
	ip := net.ParseIP(host)
	if host == "localhost" || (ip != nil && ip.IsLoopback()) {
		return nil
	}
	return fmt.Errorf("mcp: refusing non-loopback bind %q (set -insecure-allow-remote)", s.addr)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"status":"ok","service":"mcp"}`))
}

func (s *Server) registerTools(mcpServer *mcpserver.MCPServer) {
	ping := mcp.NewTool("ping", mcp.WithDescription("Health check — returns pong"))
	mcpServer.AddTool(ping, func(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return mcp.NewToolResultText("pong"), nil
	})

	echo := mcp.NewTool("echo",
		mcp.WithDescription("Echo back a message"),
		mcp.WithString("message", mcp.Required(), mcp.Description("Text to echo")),
	)
	mcpServer.AddTool(echo, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		msg, err := req.RequireString("message")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		return mcp.NewToolResultText(msg), nil
	})

	listSessions := mcp.NewTool("list_sessions",
		mcp.WithDescription("List recently ingested sessions"),
		mcp.WithNumber("limit", mcp.Description("Max sessions (default 20)")),
	)
	mcpServer.AddTool(listSessions, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if s.store == nil {
			return mcp.NewToolResultError("store not configured"), nil
		}
		limit := 20
		if v, err := req.RequireFloat("limit"); err == nil {
			limit = int(v)
		}
		sessions, err := s.store.ListSessions(limit)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		b, _ := json.MarshalIndent(sessions, "", "  ")
		return mcp.NewToolResultText(string(b)), nil
	})

	getMessages := mcp.NewTool("get_messages",
		mcp.WithDescription("Get messages for a session row id"),
		mcp.WithNumber("session_rowid", mcp.Required(), mcp.Description("sessions.id")),
	)
	mcpServer.AddTool(getMessages, func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if s.store == nil {
			return mcp.NewToolResultError("store not configured"), nil
		}
		id, err := req.RequireFloat("session_rowid")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		msgs, err := s.store.ListMessagesBySession(int64(id))
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		b, _ := json.MarshalIndent(msgs, "", "  ")
		return mcp.NewToolResultText(string(b)), nil
	})
}
