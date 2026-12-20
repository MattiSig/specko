package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hosted mode is for a trusted HTTPS edge and a single personal installation.
// All configured components share one read and review audience.
type hosted struct {
	owner                     int64
	origin, dir, read, review string
	pairs                     []config
	mu                        sync.Mutex
	app                       registration
	active                    atomic.Pointer[http.ServeMux]
}

type registration struct {
	ID           int64
	Slug         string
	PEM          string
	Secret       string `json:"webhook_secret"`
	Owner        struct{ ID int64 }
	Installation int64
}

func (h *hosted) validate() error {
	u, err := url.Parse(h.origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || h.origin != "https://"+u.Host || h.owner <= 0 {
		return errors.New("set SPECKO_ORIGIN to the public HTTPS origin and SPECKO_OWNER_ID to the numeric GitHub user ID")
	}
	if !protectedToken(h.read) || !protectedToken(h.review) || h.review == h.read {
		return errors.New("distinct strong MCP read and review tokens required")
	}
	if len(h.pairs) == 0 {
		return errors.New("no configured pairs")
	}
	components := map[string]bool{}
	apps := map[int64]bool{}
	for _, p := range h.pairs {
		if p.Sync == nil || p.Application.WriteBranch != "" || p.Lore.WriteBranch != "" || components[p.Component] || apps[p.Application.ID] || p.Lore.ID != h.pairs[0].Lore.ID || p.Lore.Name != h.pairs[0].Lore.Name {
			return errors.New("use distinct components and application IDs, one shared Lore repository and read-only MCP")
		}
		components[p.Component], apps[p.Application.ID] = true, true
		p.AppID, p.InstallationID = "pending", 1
		if err := p.validate(); err != nil {
			return err
		}
	}
	return nil
}

func runHosted() error {
	owner, _ := strconv.ParseInt(os.Getenv("SPECKO_OWNER_ID"), 10, 64)
	h := &hosted{owner: owner, origin: os.Getenv("SPECKO_ORIGIN"), dir: os.Getenv("SPECKO_SYNC_DIR"), read: os.Getenv("SPECKO_APP_READ_TOKEN"), review: os.Getenv("SPECKO_REVIEW_TOKEN")}
	dec := json.NewDecoder(strings.NewReader(os.Getenv("SPECKO_PAIRS")))
	dec.DisallowUnknownFields()
	if dec.Decode(&h.pairs) != nil || dec.Decode(new(any)) != io.EOF {
		return errors.New("invalid SPECKO_PAIRS")
	}
	if err := h.validate(); err != nil {
		return err
	}
	if _, err := openQueue(h.dir); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(h.dir, "registration.json"))
	if err == nil {
		if json.Unmarshal(b, &h.app) != nil || h.app.Owner.ID != owner {
			return errors.New("invalid stored registration")
		}
		if h.app.Installation > 0 {
			if err = h.start(h.app); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	port, err := strconv.ParseUint(os.Getenv("PORT"), 10, 16)
	if err != nil || port == 0 {
		return errors.New("configure PORT behind a trusted TLS proxy")
	}
	server := http.Server{Addr: fmt.Sprintf(":%d", port), Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 50 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	return server.ListenAndServe()
}

func (h *hosted) persist(a registration) error {
	f, err := os.CreateTemp(h.dir, ".setup-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(a); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), filepath.Join(h.dir, "registration.json")); err != nil {
		return err
	}
	h.app = a
	return nil
}

func (a registration) githubClient() (github, error) {
	k, err := parseKey([]byte(a.PEM))
	if err != nil {
		return github{}, err
	}
	return newGitHub(config{AppID: strconv.FormatInt(a.ID, 10), InstallationID: a.Installation}, k), nil
}

func (h *hosted) start(a registration) error {
	return h.routes(a, true)
}

func (h *hosted) routes(a registration, workers bool) error {
	g, err := a.githubClient()
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	queues := map[int64]jobQueue{}
	services := map[int64]service{}
	for _, p := range h.pairs {
		p.AppID, p.InstallationID = g.appID, a.Installation
		q, err := openQueue(filepath.Join(h.dir, p.Component))
		if err != nil {
			return err
		}
		s := service{cfg: p, gh: g, approvalKey: []byte(h.review)}
		queues[p.Application.ID] = q
		services[p.Application.ID] = s
		prefix := "/components/" + p.Component
		mux.Handle(prefix+"/", http.StripPrefix(prefix, s.syncHandler(s.handler(h.read, ""), a.Secret, h.review, q.add)))
	}
	mux.Handle("POST /sync/github", webhook(a.Secret, func(event string, d delivery) bool {
		s, ok := services[d.Repository.ID]
		return ok && s.relevant(event, d)
	}, func(j syncJob) error { return queues[j.Delivery.Repository.ID].add(j) }))
	for id, s := range services {
		if workers {
			go queues[id].run(context.Background(), s.process)
		}
	}
	h.active.Store(mux)
	return nil
}

const stateCookie = "__Host-specko-setup"

func (h *hosted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; style-src 'unsafe-inline'; form-action https://github.com")
	if r.URL.Path == "/healthz" {
		fmt.Fprintln(w, "ok")
		return
	}
	if r.Host != strings.TrimPrefix(h.origin, "https://") {
		http.Error(w, "unknown host", 421)
		return
	}
	if mux := h.active.Load(); mux != nil {
		if r.URL.Path == "/" || r.URL.Path == "/installed" {
			page(w, "Connected", "GitHub installation verified. Specko Sync is listening for pull request events.", "")
			return
		}
		mux.ServeHTTP(w, r)
		return
	}
	if r.Method != "GET" {
		http.Error(w, "setup required", 503)
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.active.Load() != nil {
		http.Redirect(w, r, "/", 303)
		return
	}
	switch r.URL.Path {
	case "/":
		if h.app.ID == 0 {
			h.manifest(w)
			return
		}
		page(w, "Install the GitHub App", "Choose only the application and knowledge repositories for this installation.", `<a href="https://github.com/apps/`+h.app.Slug+`/installations/new">Choose repositories →</a>`)
	case "/callback":
		cookie, err := r.Cookie(stateCookie)
		if err != nil || !tokenMatches(r.URL.Query().Get("state"), cookie.Value) || h.app.ID != 0 {
			http.Error(w, "restart setup in the original browser", 403)
			return
		}
		if err = h.convert(r.Context(), r.URL.Query().Get("code")); err != nil {
			http.Error(w, "Registration failed. Check the GitHub account and restart setup.", 403)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: stateCookie, Path: "/", Secure: true, HttpOnly: true, MaxAge: -1})
		http.Redirect(w, r, "/", 303)
	case "/installed":
		id, _ := strconv.ParseInt(r.URL.Query().Get("installation_id"), 10, 64)
		if err := h.install(r.Context(), id); err != nil {
			http.Error(w, "Check the installation owner and selected repositories, then retry this page.", 409)
			return
		}
		http.Redirect(w, r, "/", 303)
	default:
		http.NotFound(w, r)
	}
}

func (h *hosted) manifest(w http.ResponseWriter) {
	state := rand.Text()
	http.SetCookie(w, &http.Cookie{Name: stateCookie, Value: state, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode, Path: "/", MaxAge: 600})
	manifest, _ := json.Marshal(map[string]any{
		"name": "Specko Sync " + rand.Text()[:8], "url": h.origin, "redirect_url": h.origin + "/callback", "setup_url": h.origin + "/installed", "public": false,
		"hook_attributes": map[string]any{"url": h.origin + "/sync/github", "active": true},
		"default_events":  []string{"pull_request"}, "default_permissions": map[string]string{"contents": "write", "pull_requests": "read"},
	})
	page(w, "Connect GitHub", "Register a private GitHub App, then select the repositories to sync. Only the configured owner can finish setup.", fmt.Sprintf(`<form action="https://github.com/settings/apps/new?state=%s" method="post"><input type="hidden" name="manifest" value="%s"><button>Create GitHub App →</button></form>`, state, html.EscapeString(string(manifest))))
}

func (h *hosted) convert(ctx context.Context, code string) error {
	if !partPattern.MatchString(code) {
		return errors.New("invalid code")
	}
	var a registration
	g := newGitHub(config{}, nil)
	if err := g.api(ctx, http.MethodPost, "/app-manifests/"+code+"/conversions", "", nil, &a); err != nil {
		return err
	}
	if a.ID <= 0 || a.Owner.ID != h.owner || !partPattern.MatchString(a.Slug) || len(a.Secret) < 16 {
		return errors.New("unexpected registration")
	}
	if _, err := a.githubClient(); err != nil {
		return err
	}
	a.Installation = 0
	return h.persist(a)
}

func (h *hosted) install(ctx context.Context, id int64) error {
	a := h.app
	if a.ID <= 0 || id <= 0 {
		return errors.New("missing installation")
	}
	a.Installation = id
	g, err := a.githubClient()
	if err != nil {
		return err
	}
	jwt, err := g.appJWT()
	if err != nil {
		return err
	}
	var found struct {
		ID        int64
		Account   struct{ ID int64 }
		AppID     int64  `json:"app_id"`
		Selection string `json:"repository_selection"`
	}
	if err = g.api(ctx, http.MethodGet, fmt.Sprintf("/app/installations/%d", id), jwt, nil, &found); err != nil {
		return err
	}
	if found.ID != id || found.AppID != a.ID || found.Account.ID != h.owner || found.Selection != "selected" {
		return errors.New("expected selected repositories on the configured account")
	}
	ids := []int64{h.pairs[0].Lore.ID}
	for _, p := range h.pairs {
		ids = append(ids, p.Application.ID)
	}
	if _, err = g.token(ctx, "read", ids...); err != nil {
		return err
	}
	if err = h.persist(a); err != nil {
		return err
	}
	return h.start(a)
}

func page(w http.ResponseWriter, title, description, action string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Specko Sync</title>
<style>body{margin:0;background:#f6f7f3;color:#172e29;font:17px/1.6 system-ui}main{max-width:31rem;margin:14vh auto;padding:2rem}b{color:#236752}h1{font-size:clamp(2rem,6vw,2.7rem);line-height:1.15;letter-spacing:-.04em;margin:2.5rem 0 1rem}p{color:#415753}button,a{display:inline-block;margin-top:1rem;background:#165744;border:0;border-radius:.5rem;color:white;padding:.8rem 1.25rem;font:600 1rem system-ui;cursor:pointer;text-decoration:none}button:hover,a:hover{background:#113e32}</style>
<main><b>Specko Sync</b><h1>%s</h1><p>%s</p>%s</main></html>`, html.EscapeString(title), html.EscapeString(description), action)
}
