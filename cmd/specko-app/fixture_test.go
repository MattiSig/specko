package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func hash(ch string) string { return strings.Repeat(ch, 40) }

type fixture struct {
	mu      sync.Mutex
	t       *testing.T
	key     *rsa.PrivateKey
	refs    map[string]string
	commits map[string]map[string]any
	files   map[string]string
	tokens  map[string]grant
	writes  int
	deny    bool
	race    bool
}

type grant struct {
	ids   []int64
	level string
}

func gitCommit(sha, tree, msg string, parents ...string) map[string]any {
	var p []map[string]string
	for _, id := range parents {
		p = append(p, map[string]string{"sha": id})
	}
	return map[string]any{"sha": sha, "tree": map[string]string{"sha": tree}, "message": msg, "parents": p}
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fixture) verifyAppJWT(jwt string) bool {
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(&f.key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss      string
		Iat, Exp int64
	}
	if err != nil || json.Unmarshal(b, &c) != nil {
		return false
	}
	now := time.Now().Unix()
	return c.Iss == "app-fixture" && c.Iat <= now && c.Exp > now && c.Exp <= now+600
}

func (f *fixture) serve(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := req.URL.Path
	bearer := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	if p == "/app/installations/12/access_tokens" && req.Method == http.MethodPost {
		f.issueToken(w, req, bearer)
		return
	}
	var id int64
	var r, rest string
	for name, rid := range map[string]int64{"octo/app": 1, "octo/lore": 2} {
		if suffix, yes := strings.CutPrefix(p, "/repos/"+name+"/"); yes {
			r, rest, id = name, suffix, rid
			break
		}
	}
	g, ok := f.tokens[bearer]
	if !ok || id == 0 || !slices.Contains(g.ids, id) || (req.Method != http.MethodGet && g.level != "write") {
		f.t.Errorf("unexpected GitHub access %s %s with grant %+v", req.Method, p, g)
		http.Error(w, "denied", 403)
		return
	}
	if req.Method == http.MethodGet {
		f.serveRead(w, req, r, rest, id)
		return
	}
	f.serveWrite(w, req, r, rest, id)
}

func (f *fixture) issueToken(w http.ResponseWriter, req *http.Request, bearer string) {
	var body struct {
		IDs         []int64           `json:"repository_ids"`
		Permissions map[string]string `json:"permissions"`
	}
	if !f.verifyAppJWT(bearer) || json.NewDecoder(req.Body).Decode(&body) != nil || len(body.IDs) == 0 || len(body.Permissions) != 1 {
		http.Error(w, "bad token request", 400)
		return
	}
	level := body.Permissions["contents"]
	if (level != "read" && level != "write") || (level == "write" && len(body.IDs) != 1) {
		f.t.Errorf("overbroad token request: %#v", body)
		http.Error(w, "overbroad", 400)
		return
	}
	if f.deny {
		http.Error(w, "PRIVATE PROVIDER DETAIL", 403)
		return
	}
	token := fmt.Sprintf("fixture-%d", len(f.tokens)+1)
	f.tokens[token] = grant{body.IDs, level}
	reply(w, map[string]string{"token": token})
}

func (f *fixture) serveRead(w http.ResponseWriter, req *http.Request, r, rest string, id int64) {
	if name, ok := strings.CutPrefix(rest, "git/ref/heads/"); ok {
		sha := f.refs[r+":"+name]
		if sha == "" {
			http.NotFound(w, req)
			return
		}
		reply(w, map[string]any{"ref": "refs/heads/" + name, "object": map[string]string{"type": "commit", "sha": sha}})
		return
	}
	if rev, ok := strings.CutPrefix(rest, "git/commits/"); ok {
		c := f.commits[r+":"+rev]
		if c == nil {
			http.NotFound(w, req)
			return
		}
		reply(w, c)
		return
	}
	if name, ok := strings.CutPrefix(rest, "contents/"); ok {
		body, exists := f.files[r+":"+req.URL.Query().Get("ref")+":"+name]
		if !exists {
			http.NotFound(w, req)
			return
		}
		reply(w, map[string]any{"type": "file", "encoding": "base64", "size": len(body), "content": base64.StdEncoding.EncodeToString([]byte(body))})
		return
	}
	if rev, ok := strings.CutPrefix(rest, "git/trees/"); ok {
		entries := []treeEntry{}
		if rev == hash("d") && id == 1 {
			entries = append(entries, treeEntry{Path: "src", Mode: "040000", Type: "tree", SHA: hash("8")})
		} else if rev == hash("8") && id == 1 {
			entries = append(entries, treeEntry{Path: "app.go", Mode: "100755", Type: "blob", SHA: hash("9")},
				treeEntry{Path: "redirect.go", Mode: "120000", Type: "blob", SHA: hash("9")})
		}
		reply(w, gitTree{SHA: rev, Entries: entries})
		return
	}
	f.t.Errorf("unexpected GET %s", req.URL.Path)
	http.NotFound(w, req)
}

func (f *fixture) serveWrite(w http.ResponseWriter, req *http.Request, r, rest string, id int64) {
	if rest == "git/trees" && req.Method == http.MethodPost {
		f.writes++
		var data struct {
			Base string              `json:"base_tree"`
			Tree []map[string]string `json:"tree"`
		}
		if json.NewDecoder(req.Body).Decode(&data) != nil || data.Base != hash("d") || len(data.Tree) != 1 || data.Tree[0]["content"] == "" || (id == 1 && data.Tree[0]["mode"] != "100755") {
			f.t.Errorf("bad tree input: %+v", data)
			http.Error(w, "bad input", 400)
			return
		}
		reply(w, map[string]string{"sha": hash("e")})
		return
	}
	if rest == "git/commits" && req.Method == http.MethodPost {
		f.writes++
		var data struct {
			Tree, Message string
			Parents       []string
		}
		if json.NewDecoder(req.Body).Decode(&data) != nil || len(data.Parents) != 1 || data.Parents[0] != f.refs[r+":review"] {
			f.t.Errorf("bad commit input: %+v", data)
			http.Error(w, "bad input", 400)
			return
		}
		f.commits[r+":"+hash("f")] = gitCommit(hash("f"), data.Tree, data.Message, data.Parents...)
		reply(w, map[string]string{"sha": hash("f")})
		return
	}
	if name, ok := strings.CutPrefix(rest, "git/refs/heads/"); ok && req.Method == http.MethodPatch {
		f.writes++
		var data struct {
			SHA   string
			Force *bool
		}
		if json.NewDecoder(req.Body).Decode(&data) != nil || name != "review" || data.Force == nil || *data.Force || data.SHA != hash("f") {
			f.t.Errorf("unsafe ref update: %+v", data)
			http.Error(w, "bad input", 400)
			return
		}
		if f.race {
			http.Error(w, "not fast-forward", 422)
			return
		}
		f.refs[r+":"+name] = data.SHA
		reply(w, map[string]string{"sha": data.SHA})
		return
	}
	f.t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
	http.NotFound(w, req)
}

func newFixture(t *testing.T) (service, *fixture) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, key: k, refs: map[string]string{
		"octo/app:main": hash("a"), "octo/app:review": hash("a"),
		"octo/lore:main": hash("3"), "octo/lore:review": hash("3"),
		"octo/lore:specko-env/p/c/production": hash("4"),
		"octo/lore:specko-pub/p/c/production": hash("5"),
	}, commits: map[string]map[string]any{
		"octo/app:" + hash("a"):  gitCommit(hash("a"), hash("d"), "application"),
		"octo/lore:" + hash("2"): gitCommit(hash("2"), hash("d"), "Checkpoint\n\nSpecko-Code: p/c@"+hash("a")),
		"octo/lore:" + hash("3"): gitCommit(hash("3"), hash("d"), "Review", hash("2"), hash("1")),
		"octo/lore:" + hash("4"): gitCommit(hash("4"), hash("d"), "Deploy p/c/production\n\nCode: "+hash("a")+"\nSnapshot: "+hash("2"), hash("2")),
		"octo/lore:" + hash("5"): gitCommit(hash("5"), hash("d"), "Publish p/c/production for "+hash("4")+"\n\nCode: "+hash("a")+"\nSnapshot: "+hash("6"), hash("6")),
		"octo/lore:" + hash("6"): gitCommit(hash("6"), hash("d"), "Correction\n\nSpecko-Code: p/c@"+hash("a"), hash("2")),
	}, files: map[string]string{
		"octo/app:" + hash("a") + ":src/app.go":      "package app",
		"octo/lore:" + hash("2") + ":specs/intro.md": "# exact checkpoint",
		"octo/lore:" + hash("6") + ":specs/intro.md": "# published correction",
	}, tokens: map[string]grant{}}
	testGH := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(testGH.Close)
	c := config{AppID: "app-fixture", InstallationID: 12, Project: "p", Component: "c",
		Application: repository{Name: "octo/app", ID: 1, ReadBranch: "main", WriteBranch: "review", WritePrefixes: []string{"src/"}},
		Lore:        repository{Name: "octo/lore", ID: 2, ReadBranch: "main", WriteBranch: "review", WritePrefixes: []string{"specs/"}}}
	if err = c.validate(); err != nil {
		t.Fatal(err)
	}
	g := newGitHub(c, k)
	g.base = testGH.URL
	return service{cfg: c, gh: g}, f
}
