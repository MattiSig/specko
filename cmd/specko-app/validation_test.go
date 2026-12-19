package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestRepositoryWriteSettings(t *testing.T) {
	for _, tc := range []struct {
		name, branch, prefix   string
		allowReadBranch, valid bool
	}{
		{"read only", "", "", false, true},
		{"scope without branch", "", "src/", false, false},
		{"branch without scope", "review", "", false, false},
		{"directory requires slash", "review", "src", false, false},
		{"review branch", "review", "src/", false, true},
		{"implicit main write", "main", "src/", false, false},
		{"explicit main write", "main", "src/", true, true},
		{"unnecessary override", "review", "src/", true, false},
		{"release branch", "specko-env/p/c/prod", "src/", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := repository{Name: "octo/app", ID: 1, ReadBranch: "main", WriteBranch: tc.branch, AllowWriteToReadBranch: tc.allowReadBranch}
			if tc.prefix != "" {
				r.WritePrefixes = []string{tc.prefix}
			}
			if err := r.validate(); (err == nil) != tc.valid {
				t.Fatalf("validate() = %v, want valid=%t", err, tc.valid)
			}
		})
	}
}

func TestWriteBatchValidation(t *testing.T) {
	r := repository{WriteBranch: "review", WritePrefixes: []string{"src/"}}
	full := strings.Repeat("x", maxFileBytes)
	for _, tc := range []struct {
		name  string
		files []changeFile
	}{
		{"empty application", nil},
		{"duplicate", []changeFile{{"src/A", ""}, {"src/a", ""}}},
		{"overlap", []changeFile{{"src/a/b", ""}, {"src/a", ""}}},
		{"binary", []changeFile{{"src/a", "a\x00b"}}},
		{"oversized file", []changeFile{{"src/a", full + "x"}}},
		{"oversized batch", []changeFile{{"src/a", full}, {"src/b", full}, {"src/c", "x"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := writeInput{ExpectedHead: hash("a"), Message: "Update", Files: tc.files}
			if err := checkWrite(r, in, false); err == nil {
				t.Fatal("accepted invalid batch")
			}
		})
	}
}

func TestRejectAmbiguousCredentials(t *testing.T) {
	h := service{}.handler("reader", "writer")
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Add("Authorization", "Bearer reader")
	req.Header.Add("Authorization", "Bearer writer")
	response := httptest.NewRecorder()
	h.ServeHTTP(response, req)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("got HTTP %d", response.Code)
	}
}

func TestEmptyCheckpointReusesParentTree(t *testing.T) {
	s, f := newFixture(t)
	in := checkpointInput{Code: hash("a"), Write: writeInput{ExpectedHead: hash("3"), Message: "Bind code"}}
	out, err := s.checkpointLore(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	parent := f.commits["octo/lore:"+in.Write.ExpectedHead]
	child := f.commits["octo/lore:"+out.Commit]
	if f.writes != 2 || !reflect.DeepEqual(child["tree"], parent["tree"]) {
		t.Fatal("empty checkpoint should only create a commit and update the branch")
	}
}

func TestMissingTreeEntriesRefuseWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		reply(w, map[string]string{"sha": hash("a")})
	}))
	t.Cleanup(server.Close)
	g := github{base: server.URL, client: server.Client()}
	_, err := g.fileMode(t.Context(), repository{Name: "octo/app"}, "fixture", hash("a"), "src/app.go", make(map[string]gitTree))
	if err == nil {
		t.Fatal("missing tree entries treated as a new file")
	}
}
