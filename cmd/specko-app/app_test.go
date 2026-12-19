package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestReadsExactRevisionAndEffectivePublication(t *testing.T) {
	s, f := newFixture(t)
	ctx := t.Context()
	a, err := s.readApp(ctx, appRead{Code: hash("a"), Path: "src/app.go"})
	if err != nil || a.Text != "package app" {
		t.Fatalf("app read %+v: %v", a, err)
	}
	l, err := s.readLore(ctx, loreRead{Code: hash("a"), Path: "specs/intro.md"})
	if err != nil || l.Revision != hash("2") || l.Text != "# exact checkpoint" {
		t.Fatalf("exact read %+v: %v", l, err)
	}
	in := loreRead{Environment: "production", Path: "specs/intro.md"}
	l, err = s.readLore(ctx, in)
	if err != nil || l.Revision != hash("6") || l.Deployment != hash("4") || l.Publication != hash("5") {
		t.Fatalf("publication %+v: %v", l, err)
	}
	f.mu.Lock()
	f.commits["octo/lore:"+hash("5")]["message"] = "Publish p/c/production for " + hash("7")
	f.mu.Unlock()
	l, err = s.readLore(ctx, in)
	if err != nil || l.Revision != hash("2") || l.Publication != "" {
		t.Fatalf("stale publication overrode deployment: %+v %v", l, err)
	}
	f.mu.Lock()
	f.deny = true
	f.mu.Unlock()
	_, err = s.readLore(ctx, in)
	if !errors.Is(err, errMissing) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("revoked access or detail leak: %v", err)
	}
}

func TestWritesEachRepoWithOptimisticGuard(t *testing.T) {
	s, f := newFixture(t)
	ctx := t.Context()
	in := writeInput{ExpectedHead: hash("a"), Message: "Update app", Files: []changeFile{{"src/app.go", "package app"}}}
	out, err := s.writeApplication(ctx, in)
	if err != nil || out.Repository != "octo/app" || out.Commit != hash("f") {
		t.Fatalf("app write %+v %v", out, err)
	}
	f.mu.Lock()
	writes := f.writes
	f.mu.Unlock()
	if _, err = s.writeApplication(ctx, in); !errors.Is(err, errConflict) {
		t.Fatalf("stale head: %v", err)
	}
	f.mu.Lock()
	if f.writes != writes {
		t.Error("stale head attempted a write")
	}
	f.mu.Unlock()
	l := writeInput{ExpectedHead: hash("3"), Message: "Update Lore", Files: []changeFile{{"specs/intro.md", "# update"}}}
	out, err = s.checkpointLore(ctx, checkpointInput{Code: hash("f"), Write: l})
	if err != nil || out.Repository != "octo/lore" || out.Code != hash("f") {
		t.Fatalf("lore write %+v %v", out, err)
	}
	f.mu.Lock()
	message := f.commits["octo/lore:"+hash("f")]["message"]
	gotRef := f.refs["octo/lore:main"]
	f.mu.Unlock()
	if message != "Update Lore\n\nSpecko-Code: p/c@"+hash("f") || gotRef != hash("3") {
		t.Fatalf("bad trailer or wrong branch: %q %s", message, gotRef)
	}
}

func TestExactWritePathDoesNotGrantSiblingFiles(t *testing.T) {
	r := repository{WriteBranch: "review", WritePaths: []string{"README.md"}}
	in := writeInput{ExpectedHead: hash("a"), Message: "Update", Files: []changeFile{{"README.md", "# update"}}}
	if err := checkWrite(r, in, false); err != nil {
		t.Fatal(err)
	}
	in.Files[0].Path = "README.md.old"
	if err := checkWrite(r, in, false); err == nil {
		t.Fatal("exact path widened to prefix")
	}
}

func TestConflictingUpdateAndUnsafeWriteAreRefused(t *testing.T) {
	s, f := newFixture(t)
	good := writeInput{ExpectedHead: hash("a"), Message: "Update", Files: []changeFile{{"src/app.go", "package app"}}}
	for _, path := range []string{"outside.go", "src/../other.go", "src/.github/workflows/test.yml", "src/a%2fb.go", "src-other/test.go"} {
		bad := good
		bad.Files = []changeFile{{path, "x"}}
		if _, err := s.writeApplication(t.Context(), bad); err == nil {
			t.Errorf("accepted out of scope path %q", path)
		}
	}
	f.mu.Lock()
	if len(f.tokens) != 0 || f.writes != 0 {
		t.Error("invalid write contacted GitHub")
	}
	f.mu.Unlock()
	redirect := good
	redirect.Files = []changeFile{{"src/redirect.go", "No links"}}
	if _, err := s.writeApplication(t.Context(), redirect); err == nil {
		t.Fatal("symlink was overwritten")
	}
	f.mu.Lock()
	if f.writes != 0 {
		t.Error("symlink check reached a write")
	}
	f.race = true
	f.mu.Unlock()
	if _, err := s.writeApplication(t.Context(), good); !errors.Is(err, errConflict) {
		t.Fatalf("concurrent update: %v", err)
	}
	f.mu.Lock()
	if f.refs["octo/app:review"] != hash("a") {
		t.Error("concurrent update moved branch")
	}
	f.mu.Unlock()
}

type testTransport struct{ token string }

func (a testTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r := req.Clone(req.Context())
	r.Header.Set("Authorization", "Bearer "+a.token)
	return http.DefaultTransport.RoundTrip(r)
}

func client(t *testing.T, server, token string) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "0.1.0"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: server + "/mcp",
		HTTPClient: &http.Client{Transport: testTransport{token}, Timeout: 4 * time.Second}, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestMCPEnforcesReadAndWriteCredentials(t *testing.T) {
	s, _ := newFixture(t)
	h := httptest.NewServer(s.handler("reader-fixture", "writer-fixture"))
	t.Cleanup(h.Close)
	response, err := http.Post(h.URL+"/mcp", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatalf("anonymous MCP: %d", response.StatusCode)
	}
	ro := client(t, h.URL, "reader-fixture")
	rw := client(t, h.URL, "writer-fixture")
	for _, test := range []struct {
		session *mcp.ClientSession
		want    []string
	}{
		{ro, []string{"read_application", "read_lore", "repository_head"}},
		{rw, []string{"checkpoint_lore", "read_application", "read_lore", "repository_head", "write_application"}},
	} {
		out, err := test.session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, tool := range out.Tools {
			names = append(names, tool.Name)
		}
		slices.Sort(names)
		if !reflect.DeepEqual(names, test.want) {
			t.Fatalf("tools %v, want %v", names, test.want)
		}
	}
	args := writeInput{ExpectedHead: hash("a"), Message: "From MCP", Files: []changeFile{{"src/app.go", "package app"}}}
	result, rerr := ro.CallTool(t.Context(), &mcp.CallToolParams{Name: "write_application", Arguments: args})
	if rerr == nil && !result.IsError {
		t.Fatal("reader could invoke a write")
	}
	result, rerr = rw.CallTool(t.Context(), &mcp.CallToolParams{Name: "write_application", Arguments: args})
	if rerr != nil || result.IsError {
		t.Fatalf("writer could not write: %+v, %v", result, rerr)
	}
}
