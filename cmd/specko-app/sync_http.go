package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"
)

func (s service) syncHandler(next http.Handler, secret, reviewToken string, enqueue func(syncJob) error) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", next)
	mux.Handle("POST /sync/github", webhook(secret, s.relevant, enqueue))
	mux.Handle("/sync/review/{pr}", http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if !tokenMatches(bearerToken(r.Header), reviewToken) {
			http.Error(w, "unauthorized", 401)
			return
		}
		n, err := strconv.Atoi(r.PathValue("pr"))
		if err != nil || n < 1 {
			http.Error(w, "invalid PR", 400)
			return
		}
		if r.Method != "GET" && r.Method != "POST" {
			http.Error(w, "method not allowed", 405)
			return
		}
		var pin *reviewPin
		if r.Method == "POST" {
			pin = new(reviewPin)
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
			dec.DisallowUnknownFields()
			if dec.Decode(pin) != nil || dec.Decode(new(any)) != io.EOF {
				http.Error(w, "invalid pin", 400)
				return
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		view, err := s.review(ctx, n, pin)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(view)
	})))
	return mux
}

func (s service) review(ctx context.Context, n int, pin *reviewPin) (comparison, error) {
	var view comparison
	p, err := s.pullRequest(ctx, n)
	if err != nil {
		return view, err
	}
	if p.State != "open" || p.Merged {
		return view, errors.New("review requires an open PR")
	}
	r := s.cfg.Lore
	token, err := s.gh.token(ctx, "read", r.ID)
	if err != nil {
		return view, err
	}
	target, err := s.gh.ref(ctx, r, token, r.ReadBranch)
	if err != nil {
		return view, err
	}
	view, err = s.comparison(ctx, p, token, target)
	if err != nil {
		return view, err
	}
	if err = s.checkDivergence(ctx, token, view); err != nil {
		return view, err
	}
	if pin != nil {
		if *pin != view.Pin {
			return view, errConflict
		}
		err = s.approve(ctx, n, view)
	}
	return view, err
}

type delivery struct {
	Action                   string
	Number                   int
	Installation, Repository struct{ ID int64 }
	PullRequest              pull `json:"pull_request"`
	Deployment               struct {
		ID               int64
		SHA, Environment string
	}
	Status struct {
		ID                 int64
		State, Environment string
	} `json:"deployment_status"`
}

// Opening, updating and abandoning a PR require no persistent writes.
// The live PR and matching Lore branch supply the association on demand.
func (s service) relevant(event string, d delivery) bool {
	if d.Installation.ID != s.cfg.InstallationID || d.Repository.ID != s.cfg.Application.ID {
		return false
	}
	switch event {
	case "pull_request":
		return d.Action == "closed" && d.PullRequest.Merged && d.PullRequest.Base.Ref == s.cfg.Application.ReadBranch
	case "deployment_status":
		return s.cfg.Sync.Environment != "" && d.Deployment.Environment == s.cfg.Sync.Environment && d.Status.State == "success"
	}
	return false
}

func (s service) process(ctx context.Context, j syncJob) error {
	d := j.Delivery
	if !s.relevant(j.Event, d) {
		return errors.New("delivery outside configured scope")
	}
	if j.Event == "deployment_status" {
		return s.deployed(ctx, d)
	}
	if d.Number < 1 {
		return errors.New("invalid pull request")
	}
	p, err := s.pullRequest(ctx, d.Number)
	if err != nil {
		return err
	}
	if !p.Merged || p.Head.SHA != d.PullRequest.Head.SHA || p.MergeSHA != d.PullRequest.MergeSHA {
		return errConflict
	}
	if err = s.integrate(ctx, p); err != nil {
		return fmt.Errorf("PR %d: %w", d.Number, err)
	}
	return nil
}

func webhook(secret string, accept func(string, delivery) bool, enqueue func(syncJob) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			http.Error(w, "invalid payload", 400)
			return
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(body)
		if !hmac.Equal([]byte(r.Header.Get("X-Hub-Signature-256")), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) {
			http.Error(w, "invalid signature", 401)
			return
		}
		event := r.Header.Get("X-GitHub-Event")
		if event == "ping" {
			w.WriteHeader(204)
			return
		}
		var d delivery
		if json.Unmarshal(body, &d) != nil {
			http.Error(w, "invalid delivery", 400)
			return
		}
		if !accept(event, d) {
			w.WriteHeader(204)
			return
		}
		if err := enqueue(syncJob{Event: event, Delivery: d}); err != nil {
			log.Printf("sync: %v", err)
			http.Error(w, "could not accept event", 503)
			return
		}
		w.WriteHeader(202)
	}
}
