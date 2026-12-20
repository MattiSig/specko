package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const hookSecret = "fixture hook"
const reviewer = "fixture reviewer"

func request(h http.Handler, method, path string, body []byte, token, event string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	if event != "" {
		mac := hmac.New(sha256.New, []byte(token))
		mac.Write(body)
		r.Header.Set("X-Hub-Signature-256", fmt.Sprintf("sha256=%x", mac.Sum(nil)))
		r.Header.Set("X-GitHub-Event", event)
	} else {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSyncLifecycle(t *testing.T) {
	s, f := newFixture(t)
	s.cfg.Sync = &syncConfig{Paths: []string{"guide.md"}, Environment: "production"}
	if err := s.cfg.validate(); err != nil {
		t.Fatal(err)
	}
	code, merged, base, lore := hash("a"), hash("b"), hash("2"), hash("7")
	target := hash("3")
	p := pull{Number: 9, State: "open"}
	p.Head.Repo.ID, p.Base.Repo.ID = 1, 1
	p.Head.Ref, p.Base.Ref, p.Head.SHA = "feature", "main", code
	f.refs["octo/lore:feature"] = lore
	f.commits["octo/lore:"+lore] = gitCommit(lore, hash("8"), "Docs\n\n"+s.trailer(code), base)
	f.files["octo/lore:"+lore+":guide.md"] = "Reviewed"
	// Simulate another component advancing Lore main after the branch split.
	f.commits["octo/lore:"+base] = gitCommit(base, hash("9"), "Base")
	conflict := false
	commits := 0
	deployed := false
	source := "guide.md"
	status := "added"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/app/installations/12/access_tokens":
			var in struct {
				IDs         []int64 `json:"repository_ids"`
				Permissions map[string]string
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.IDs) != 1 || len(in.Permissions) != 1 {
				t.Error("unscoped token")
			}
			if in.IDs[0] == 1 {
				if in.Permissions["pull_requests"] != "read" && in.Permissions["deployments"] != "read" {
					t.Error("unexpected application permission")
				}
				reply(w, map[string]string{"token": "reader"})
			} else {
				if in.IDs[0] != 2 {
					t.Error("unexpected repository")
				}
				reply(w, map[string]string{"token": in.Permissions["contents"]})
			}
			return
		case strings.HasPrefix(path, "/repos/octo/app/"):
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer reader" {
				t.Error("unsafe application request")
			}
			switch path {
			case "/repos/octo/app/pulls/9":
				reply(w, p)
			case "/repos/octo/app/deployments":
				reply(w, []any{map[string]any{"id": 11, "sha": merged, "environment": "production"}})
			case "/repos/octo/app/deployments/11/statuses":
				reply(w, []any{map[string]any{"id": 12, "state": "success"}})
			default:
				t.Errorf("unexpected path %s", path)
			}
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		rest := strings.TrimPrefix(path, "/repos/octo/lore/")
		if rest == path {
			t.Errorf("unexpected path %s", path)
			return
		}
		if r.Method == "GET" {
			switch {
			case strings.HasPrefix(rest, "compare/"):
				reply(w, map[string]any{"merge_base_commit": map[string]string{"sha": base}, "total_commits": 1, "commits": []any{gitCommit(lore, hash("8"), "Docs", base)}, "files": []any{map[string]string{"filename": source, "status": status, "sha": hash("1")}}})
			case rest == "git/trees/"+hash("9") && status == "modified", rest == "git/trees/"+hash("d") && status == "modified", rest == "git/trees/"+hash("8") || conflict && rest == "git/trees/"+hash("d"):
				reply(w, gitTree{SHA: strings.TrimPrefix(rest, "git/trees/"), Entries: []treeEntry{{Path: "guide.md", Type: "blob", Mode: "100644", SHA: hash("1")}}})
			default:
				f.serveRead(w, r, "octo/lore", rest, 2)
			}
			return
		}
		if r.Header.Get("Authorization") != "Bearer write" {
			t.Error("missing scoped write token")
		}
		switch rest {
		case "git/refs":
			var data struct{ Ref, SHA string }
			if json.NewDecoder(r.Body).Decode(&data) != nil || !strings.HasPrefix(data.Ref, "refs/heads/specko-approved/p/c/1/9/") || data.SHA != lore {
				t.Error("invalid approval")
			}
			f.refs["octo/lore:"+strings.TrimPrefix(data.Ref, "refs/heads/")] = data.SHA
			reply(w, data)
		case "git/trees":
			f.serveWrite(w, r, "octo/lore", rest, 2)
		case "git/commits":
			var data struct {
				Tree, Message string
				Parents       []string
			}
			if json.NewDecoder(r.Body).Decode(&data) != nil {
				t.Error("invalid commit")
			}
			sha := hash("f")
			if strings.HasPrefix(data.Message, "Deploy ") {
				sha = hash("0")
				if len(data.Parents) != 2 || data.Parents[0] != hash("4") || data.Parents[1] != hash("f") {
					t.Error("bad deployment parents")
				}
			} else if len(data.Parents) != 1 || data.Parents[0] != target || !strings.HasSuffix(data.Message, s.trailer(merged)) {
				t.Error("wrong merge binding")
			}
			commits++
			f.commits["octo/lore:"+sha] = gitCommit(sha, data.Tree, data.Message, data.Parents...)
			reply(w, map[string]string{"sha": sha})
		case "git/refs/heads/main", "git/refs/heads/specko-env/p/c/production":
			var data struct {
				SHA   string
				Force *bool
			}
			if json.NewDecoder(r.Body).Decode(&data) != nil || data.Force == nil || *data.Force || r.Method != "PATCH" {
				t.Error("unsafe update")
			}
			f.refs["octo/lore:"+strings.TrimPrefix(rest, "git/refs/heads/")] = data.SHA
			deployed = data.SHA == hash("0")
			reply(w, data)
		default:
			t.Errorf("unexpected write %s", path)
		}
	}))
	defer provider.Close()
	s.gh.base = provider.URL
	s.approvalKey = []byte(reviewer)
	h := s.syncHandler(http.NotFoundHandler(), hookSecret, reviewer, func(j syncJob) error { return s.process(t.Context(), j) })
	review := func(method string, b []byte, token string, want int) []byte {
		t.Helper()
		w := request(h, method, "/sync/review/9", b, token, "")
		if w.Code != want {
			t.Fatalf("review got %d: %s", w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	review("GET", nil, "wrong", 401)
	source = "another.md"
	review("GET", nil, reviewer, 409)
	source = "guide.md"
	status = "modified"
	f.files["octo/lore:"+base+":guide.md"] = "Previous"
	var edit comparison
	if json.Unmarshal(review("GET", nil, reviewer, 200), &edit) != nil || edit.Before["guide.md"] != "Previous" {
		t.Fatal("missing comparison base")
	}
	status = "added"
	var v comparison
	if json.Unmarshal(review("GET", nil, reviewer, 200), &v) != nil || v.Pin.Code != code || v.Pin.Lore != lore || len(v.Files) != 1 || v.Files[0].Text != "Reviewed" {
		t.Fatal(v)
	}
	review("POST", []byte("{}"), reviewer, 409)
	var d delivery
	d.Installation.ID, d.Repository.ID, d.Number, d.Action = 12, 1, 9, "closed"
	send := func(event, secret string, want int) {
		t.Helper()
		d.PullRequest = p
		b, _ := json.Marshal(d)
		w := request(h, "POST", "/sync/github", b, secret, event)
		if w.Code != want || strings.Contains(w.Body.String(), "lore") {
			t.Fatalf("webhook got %d: %s", w.Code, w.Body.String())
		}
	}
	send("pull_request", "bad", 401)
	send("pull_request", hookSecret, 204)
	p.State, p.Merged, p.MergeSHA = "closed", true, merged
	send("pull_request", hookSecret, 503)
	p.State, p.Merged = "open", false
	b, _ := json.Marshal(v.Pin)
	review("POST", b, reviewer, 200)
	p.State, p.Merged = "closed", true
	p.Head.SHA = hash("1")
	send("pull_request", hookSecret, 503)
	p.Head.SHA = code
	d.Installation.ID = 55
	send("pull_request", hookSecret, 204)
	d.Installation.ID = 12
	p.Head.Repo.ID = 4
	send("pull_request", hookSecret, 503)
	p.Head.Repo.ID = 1
	conflict = true
	send("pull_request", hookSecret, 503)
	conflict = false
	if commits != 0 {
		t.Fatal("unreviewed or conflicting merge")
	}
	send("pull_request", hookSecret, 202)
	send("pull_request", hookSecret, 202)
	if commits != 1 || deployed {
		t.Fatal("duplicate merge or deployment")
	}
	d.Deployment.ID, d.Deployment.Environment, d.Deployment.SHA = 11, "production", merged
	d.Status.ID, d.Status.State, d.Status.Environment = 12, "success", "production"
	d.Status.ID = 13
	send("deployment_status", hookSecret, 503)
	d.Status.ID = 12
	send("deployment_status", hookSecret, 202)
	send("deployment_status", hookSecret, 202)
	if !deployed || commits != 2 {
		t.Fatal("deployment missing or duplicated")
	}
}

func TestSyncQueueRestart(t *testing.T) {
	dir := t.TempDir() + "/private"
	q, err := openQueue(dir)
	if err != nil {
		t.Fatal(err)
	}
	j := syncJob{Event: "pull_request"}
	j.Delivery.Number = 17
	if err = q.add(j); err != nil {
		t.Fatal(err)
	}
	restarted, err := openQueue(dir)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	consume := func(_ context.Context, got syncJob) error {
		if got.Delivery.Number != 17 {
			t.Fatal("lost job")
		}
		calls++
		return nil
	}
	restarted.drain(t.Context(), consume)
	restarted.drain(t.Context(), consume)
	if calls != 1 {
		t.Fatal(calls)
	}
	if err = q.add(j); err != nil {
		t.Fatal(err)
	}
	q.drain(t.Context(), func(context.Context, syncJob) error { return errConflict })
	q.drain(t.Context(), consume)
	if calls != 1 {
		t.Fatal("failed job retried without backoff")
	}
}
