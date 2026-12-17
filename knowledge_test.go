package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func knowledgeTest(t *testing.T) *fixture {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("SPECKO_EMBED_MODEL", "")
	return setup(t)
}

func put(t *testing.T, file, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(body), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestPlainCheckout(t *testing.T) {
	f := knowledgeTest(t)
	f.app = f.root
	f.git("init", "-b", "main", "plain")
	f.app = filepath.Join(f.root, "plain")
	put(t, filepath.Join(f.app, ".gitignore"), "secret.md\n")
	put(t, filepath.Join(f.app, "secret.md"), "hidden")
	file := filepath.Join(f.app, "docs", "guide.md")
	put(t, file, "# First\n~~~\n## example\n~~~\n## Second\nÖrebro")
	f.git("add", ".")
	f.git("commit", "-m", "guide")
	if !strings.Contains(f.cli("index"), "1 documents, 2 sections") {
		t.Fatal("unexpected sections")
	}
	put(t, file, "# Replacement\ntext")
	f.assert(f.cli("search", "Örebro"), "No matching sections.")
	if !strings.Contains(f.cli("search", "Örebro", "--rev", "HEAD"), "guide.md:5") {
		t.Fatal("wrong citation")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	f.assert(f.cli("search", "Replacement"), "No matching sections.")
}

func TestLinkedContext(t *testing.T) {
	f := knowledgeTest(t)
	f.write("# Pausing\nPause subscriptions. BIL-014\n[Guide](guide.md)\n## Invariants\nNever double bill.")
	put(t, filepath.Join(f.app, ".specko", "guide.md"), "Customer guide")
	put(t, filepath.Join(f.app, ".specko", "adr.md"), "Rationale for BIL-014")
	for _, want := range []string{"Never double bill", "Customer guide", "Rationale"} {
		if !strings.Contains(f.cli("context", "pausing"), want) {
			t.Fatal(want)
		}
	}
	if !strings.Contains(f.cli("related", "guide.md"), "spec.md") {
		t.Fatal("missing backlink")
	}
	if !strings.Contains(f.cli("context", "pausing", "--budget", "3", "--json"), `"truncated":true`) {
		t.Fatal("missing truncation flag")
	}
	f.reject("read", "../README.md")
}

func TestBranchesAndDeploymentPin(t *testing.T) {
	f := knowledgeTest(t)
	f.cli("sync")
	f.cli("deploy", "HEAD", "--env", "production")
	f.git("switch", "-c", "feature")
	f.reject("index")
	f.cli("switch", "--from", "main")
	f.write("feature-only")
	f.cli("checkpoint", "-m", "proposal")
	f.assert(f.cli("search", "original", "--rev", "HEAD"), "No matching sections.")
	if !strings.Contains(f.cli("read", "spec.md", "--env", "production"), "original") {
		t.Fatal("deployment followed branch")
	}
	f.git("switch", "main")
	f.cli("switch")
	f.write("correction")
	f.cli("checkpoint", "-m", "amend article")
	if !strings.Contains(f.cli("read", "spec.md", "--rev", "HEAD"), "correction") {
		t.Fatal("missing correction")
	}
	if !strings.Contains(f.cli("read", "spec.md", "--env", "production"), "original") {
		t.Fatal("deployment was silently rewritten")
	}
	f.reject("read", "spec.md", "--env", "unknown")
	f.reject("index", "--rev", "HEAD", "--env", "production")
}

func TestHelpMCP(t *testing.T) {
	f := knowledgeTest(t)
	header := "---\ntype: article\nvisibility: public\nstatus: approved\n---\n"
	for name, body := range map[string]string{
		"help/public.md":   header + "# Billing\nOpen the invoice.",
		"help/internal.md": strings.Replace(header, "public", "internal", 1) + "Billing secret",
		"help/draft.md":    strings.Replace(header, "approved", "draft", 1) + "Billing secret",
		"help/gated.md":    strings.Replace(header, "status:", "plan: pro\nstatus:", 1) + "Billing secret",
		"other/public.md":  header + "Billing secret",
	} {
		put(t, filepath.Join(f.app, ".specko", name), body)
	}
	f.cli("checkpoint", "-m", "help")
	f.cli("sync")
	f.cli("deploy", "HEAD", "--env", "production")
	f.reject("index", "--help-dir", "help")
	put(t, filepath.Join(f.app, ".specko", "help/public.md"), header+"Billing secret")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, f.binary, "mcp", "--env", "production", "--help-dir", "help")
	cmd.Dir = f.app
	cmd.Env = append(os.Environ(), "SPECKO_TEST_CLI=1")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 4 {
		t.Fatalf("tools: %v %v", tools, err)
	}
	for _, test := range []struct {
		name   string
		args   map[string]any
		denied bool
	}{
		{"search", map[string]any{"query": "billing"}, false},
		{"context", map[string]any{"task": "billing"}, false},
		{"read", map[string]any{"path": "help/public.md"}, false},
		{"read", map[string]any{"path": "help/internal.md"}, true},
		{"read", map[string]any{"path": "../spec.md"}, true},
	} {
		got, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "specko." + test.name, Arguments: test.args})
		if err != nil {
			t.Fatal(err)
		}
		blob, _ := json.Marshal(got)
		if got.IsError != test.denied || strings.Contains(string(blob), "secret") || (!test.denied && !strings.Contains(string(blob), "Open the invoice")) {
			t.Fatalf("bad response %s", blob)
		}
	}
}

func TestVectorSimilarity(t *testing.T) {
	if cosine([]float64{1, 0}, []float64{1, 0}) != 1 || cosine([]float64{1, 0}, []float64{0, 1}) != 0 {
		t.Fatal("bad similarity")
	}
}

func TestHybridEmbeddingCache(t *testing.T) {
	f := knowledgeTest(t)
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var payload struct{ Input string }
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		v := []float64{1, 0}
		if strings.Contains(payload.Input, "invoice") {
			v = []float64{0, 1}
		}
		json.NewEncoder(w).Encode(map[string]any{"embeddings": [][]float64{v}})
	}))
	defer mock.Close()
	previous := embeddingURL
	embeddingURL = mock.URL
	defer func() { embeddingURL = previous }()
	f.write("# Cancel\nStop service\n## Billing\nView invoice")
	s := source{repo: repo(filepath.Join(f.app, ".specko")), model: "mock"}
	for range 2 {
		if _, _, err := s.build(); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("expected two initial embeddings, got %d", calls.Load())
	}
	f.write("# Cancel\nStop service\n## Billing\nNew invoice")
	idx, _, err := s.build()
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatal("unchanged section was re-embedded")
	}
	out, err := idx.retrieve("search", query{Query: "unsubscribe"})
	if err != nil || len(out.Hits) != 1 || out.Hits[0].Heading != "Cancel" || out.Hits[0].Reason != "semantic" {
		t.Fatalf("semantic retrieval: %+v %v", out, err)
	}
}
