package main

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func testHost(t *testing.T) *hosted {
	t.Helper()
	var pairs []config
	for i, name := range []string{"alpha", "beta"} {
		pairs = append(pairs, config{Project: "team", Component: name, Application: repository{ID: int64(i + 1), Name: "owner/" + name, ReadBranch: "main"}, Lore: repository{ID: 3, Name: "owner/lore", ReadBranch: "main"}, Sync: &syncConfig{Paths: []string{"specs/" + name + ".md"}}})
	}
	h := &hosted{owner: 5, origin: "https://sync.example.org", dir: t.TempDir(), pairs: pairs, read: strings.Repeat("a", 36), review: strings.Repeat("b", 36)}
	if err := h.validate(); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestHostedSetup(t *testing.T) {
	h := testHost(t)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", h.origin+"/", nil))
	cookie := w.Result().Cookies()[0]
	if !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || !strings.Contains(w.Body.String(), cookie.Value) || strings.Contains(w.Body.String(), "owner/lore") {
		t.Fatal("setup disclosure or invalid cookie")
	}
	fields := regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	var manifest map[string]any
	if len(fields) != 2 || json.Unmarshal([]byte(html.UnescapeString(fields[1])), &manifest) != nil || manifest["public"] != false || manifest["redirect_url"] != h.origin+"/callback" {
		t.Fatal("bad registration form")
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", h.origin+"/callback?code=untrusted&state=bad", nil))
	if w.Code != 403 {
		t.Fatal("accepted callback without state")
	}
	h.pairs[1].Application.ID = h.pairs[0].Application.ID
	if h.validate() == nil {
		t.Fatal("ambiguous app route")
	}
}

func TestHostedRouting(t *testing.T) {
	h := testHost(t)
	_, f := newFixture(t)
	a := registration{ID: 10, Installation: 12, Secret: hookSecret, PEM: string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(f.key)}))}
	a.Owner.ID = h.owner
	if err := h.persist(a); err != nil {
		t.Fatal(err)
	}
	file, err := os.Stat(filepath.Join(h.dir, "registration.json"))
	if err != nil || file.Mode().Perm() != 0600 {
		t.Fatal("registration file permissions")
	}
	if err = h.routes(a, false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alpha", "beta"} {
		for _, suffix := range []string{"/mcp", "/sync/review/1"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("GET", h.origin+"/components/"+name+suffix, nil))
			if w.Code != 401 {
				t.Fatal("authentication missing", name, suffix, w.Code)
			}
		}
	}
	body := []byte(`{"action":"closed","number":4,"installation":{"id":12},"repository":{"id":2},"pull_request":{"merged":true,"base":{"ref":"main"}}}`)
	if w := request(h, "POST", h.origin+"/sync/github", body, "bad", "pull_request"); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request(h, "POST", h.origin+"/sync/github", body, hookSecret, "pull_request"); w.Code != 202 {
		t.Fatal(w.Code)
	}
	files, _ := filepath.Glob(filepath.Join(h.dir, "*", "*.job"))
	if len(files) != 1 || filepath.Base(filepath.Dir(files[0])) != "beta" {
		t.Fatal("wrong queue", files)
	}
}
