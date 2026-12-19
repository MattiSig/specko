package main

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func tokenMatches(got, expected string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(got), []byte(expected)) == 1
}

func addAppTool[In, Out any](server *mcp.Server, name, description string, readOnly bool, fn func(context.Context, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: description}
	if readOnly {
		tool.Annotations = &mcp.ToolAnnotations{ReadOnlyHint: true}
	}
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		out, err := fn(ctx, in)
		return nil, out, err
	})
}

func (s service) server(writable bool) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "specko-app", Version: "0.1.0"}, nil)
	addAppTool(server, "repository_head", "Read the head of the configured read or write branch for the application or Lore repository.", true, s.head)
	addAppTool(server, "read_application", "Read one text file at a verified exact application commit.", true, s.readApp)
	addAppTool(server, "read_lore", "Read one Markdown file from the exact code checkpoint or effective deployment/publication snapshot.", true, s.readLore)
	if writable && s.cfg.Application.WriteBranch != "" {
		addAppTool(server, "write_application", "Commit the submitted batch of text files to the configured application branch, only if its head still matches. This may trigger ordinary GitHub push automation.", false,
			s.writeApplication)
	}
	if writable && s.cfg.Lore.WriteBranch != "" {
		addAppTool(server, "checkpoint_lore", "Commit the submitted Markdown files (or an empty exact binding) to the configured Lore branch. Does not publish or change deployment pins.", false,
			s.checkpointLore)
	}
	return server
}

func (s service) handler(readToken, writeToken string) http.Handler {
	read := streamHandler(s.server(false))
	write := streamHandler(s.server(true))
	protected := http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r.Header)
		switch {
		case tokenMatches(token, writeToken):
			write.ServeHTTP(w, r)
		case tokenMatches(token, readToken):
			read.ServeHTTP(w, r)
		default:
			w.Header().Set("WWW-Authenticate", `Bearer realm="specko-app"`)
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		}
	}))
	mux := http.NewServeMux()
	mux.Handle("/mcp", protected)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		mux.ServeHTTP(w, r)
	})
}

func bearerToken(header http.Header) string {
	values := header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	token, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func streamHandler(server *mcp.Server) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          1 << 20,
		PropagateRequestCancellation: true,
	})
}
