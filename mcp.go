package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func knowledge(app, docs repo, cmd string, args []string) error {
	var q query
	var rev, env, help string
	jsonOut := false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		switch arg {
		case "--json":
			jsonOut = true
		case "--budget", "--limit", "--rev", "--env", "--help-dir", "--line":
			if len(args) == 0 || args[0] == "" {
				return fmt.Errorf("missing value for %s", arg)
			}
			val := args[0]
			args = args[1:]
			switch arg {
			case "--env":
				env = val
			case "--rev":
				rev = val
			case "--help-dir":
				help = val
			default:
				num, err := strconv.Atoi(val)
				if err != nil || num <= 0 {
					return fmt.Errorf("expected a positive integer for %s", arg)
				}
				switch arg {
				case "--limit":
					q.Limit = num
				case "--budget":
					q.Budget = num
				case "--line":
					q.Line = num
				}
			}
		default:
			if strings.HasPrefix(arg, "-") || q.Query != "" || cmd == "mcp" || cmd == "index" {
				return fmt.Errorf("unexpected argument %q", arg)
			}
			q.Query = arg
		}
	}
	if cmd == "related" || cmd == "read" {
		q.Path = q.Query
		q.Query = ""
	}
	s, err := openSource(app, docs, rev, env, help)
	if err != nil {
		return err
	}
	idx, cache, err := s.build()
	if err != nil {
		return err
	}
	if cmd == "mcp" {
		return serve(app, docs, s, idx)
	}
	if cmd == "index" {
		n := 0
		for _, doc := range idx.Files {
			n += len(doc.Sections)
		}
		if jsonOut {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"documents": len(idx.Files), "sections": n, "revision": idx.Revision, "cache": cache})
		}
		fmt.Printf("%d documents, %d sections (%s)\n%s\n", len(idx.Files), n, idx.Revision, cache)
		return nil
	}
	out, err := idx.retrieve(cmd, q)
	if err != nil {
		return err
	}
	if jsonOut {
		return json.NewEncoder(os.Stdout).Encode(out)
	}
	for _, h := range out.Hits {
		fmt.Printf("%s:%d [%s]\n%s\n\n", h.Path, h.Line, h.Reason, h.Text)
	}
	if len(out.Hits) == 0 {
		fmt.Println("No matching sections.")
	}
	if out.Truncated {
		fmt.Println("Results truncated. Increase --budget or --limit.")
	}
	return nil
}

// A pinned server never rereads the checkout or accepts a client-selected source.
// A live development server refreshes before each call and checks branch alignment.
func serve(app, docs repo, s source, initial catalog) error {
	if s.help != "" && len(initial.Files) == 0 {
		return errors.New("no approved public articles in the selected revision")
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "specko", Version: "0.2.0"}, nil)
	descriptions := map[string]string{
		"search":  "Search sections by query. Cite path, heading and revision. Empty results mean insufficient evidence.",
		"read":    "Read a document by exact path from search results. Optional line selects a section by its returned starting line.",
		"related": "Find links, backlinks and shared requirement IDs for a document path.",
		"context": "Retrieve sections, linked evidence and relevant invariants for a task. Budget estimates source tokens. Check truncated.",
	}
	var mu sync.Mutex
	for mode, description := range descriptions {
		tool := &mcp.Tool{Name: "specko." + mode, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
		mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, q query) (*mcp.CallToolResult, results, error) {
			idx := initial
			if s.tree == "" {
				mu.Lock()
				defer mu.Unlock()
				live, err := openSource(app, docs, "", "", "")
				if err != nil {
					return nil, results{}, err
				}
				if live.repo != s.repo {
					return nil, results{}, errors.New("knowledge root changed: restart Specko")
				}
				idx, _, err = live.build()
				if err != nil {
					return nil, results{}, err
				}
			}
			if err := ctx.Err(); err != nil {
				return nil, results{}, err
			}
			out, err := idx.retrieve(mode, q)
			return nil, out, err
		})
	}
	return server.Run(context.Background(), &mcp.StdioTransport{})
}
