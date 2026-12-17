package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func knowledge(work []workspace, cmd string, args []string) error {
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
	if help != "" && len(work) != 1 {
		return errors.New("select one public --source for help mode")
	}
	load := func() (catalog, string, error) { return federate(work, rev, env, help) }
	if cmd == "mcp" {
		app := work[0].app
		original, err := config(app)
		if err != nil {
			return err
		}
		root, err := workspaceRoot(app, false)
		if err != nil {
			return err
		}
		load = func() (catalog, string, error) {
			if root != "" {
				unlock, err := lockFile(filepath.Join(filepath.Dir(root), "workspace.lock"))
				if err != nil {
					return catalog{}, "", err
				}
				defer unlock()
			}
			now, err := config(app)
			if err != nil {
				return catalog{}, "", err
			}
			current, err := workspaceRoot(app, false)
			if err != nil {
				return catalog{}, "", err
			}
			if !reflect.DeepEqual(now, original) || current != root {
				return catalog{}, "", errors.New("workspace changed; restart Specko MCP")
			}
			return federate(work, rev, env, help)
		}
	}
	idx, cache, err := load()
	if err != nil {
		return err
	}
	if cmd == "mcp" {
		return serve(load, idx, rev == "" && env == "", help != "")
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
func serve(load func() (catalog, string, error), initial catalog, live, help bool) error {
	if help && len(initial.Files) == 0 {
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
			if live {
				mu.Lock()
				defer mu.Unlock()
				var err error
				idx, _, err = load()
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
