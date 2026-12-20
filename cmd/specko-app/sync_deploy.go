package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// Only the latest successful status of the latest deployment for the
// configured environment can move its pin. Never infer a rollout from a PR.
func (s service) deployed(ctx context.Context, d delivery) error {
	env := s.cfg.Sync.Environment
	if env == "" || d.Status.State != "success" || d.Deployment.Environment != env || d.Status.Environment != env {
		return nil
	}
	code := d.Deployment.SHA
	if d.Status.ID <= 0 || d.Deployment.ID <= 0 || !shaPattern.MatchString(code) {
		return errors.New("invalid deployment")
	}
	app, r := s.cfg.Application, s.cfg.Lore
	token, err := s.gh.token(ctx, "read", r.ID)
	if err != nil {
		return err
	}
	scope := s.cfg.Project + "/" + s.cfg.Component + "/" + env
	branch := "specko-env/" + scope
	previous, err := s.gh.ref(ctx, r, token, branch)
	if err != nil && !errors.Is(err, errRefMissing) {
		return err
	}
	if previous != "" {
		last, err := s.gh.commit(ctx, r, token, previous)
		if err != nil {
			return err
		}
		current, _, err := releaseRecord(last, "Deploy "+scope)
		if err != nil {
			return err
		}
		if current == code {
			return nil
		}
	}
	snapshot, err := s.checkpoint(ctx, token, code)
	if err != nil {
		return err
	}
	c, err := s.gh.commit(ctx, r, token, snapshot)
	if err != nil {
		return err
	}
	reader, err := s.gh.scopedToken(ctx, map[string]string{"deployments": "read"}, app.ID)
	if err != nil {
		return err
	}
	path := "/repos/" + app.Name + "/deployments"
	var latest []struct {
		ID               int64
		SHA, Environment string
	}
	if err = s.gh.api(ctx, http.MethodGet, path+"?environment="+env+"&per_page=1", reader, nil, &latest); err != nil {
		return err
	}
	if len(latest) != 1 || latest[0].ID != d.Deployment.ID || latest[0].Environment != env || latest[0].SHA != code {
		return errConflict
	}
	var statuses []struct {
		ID    int64
		State string
	}
	if err = s.gh.api(ctx, http.MethodGet, fmt.Sprintf("%s/%d/statuses?per_page=1", path, d.Deployment.ID), reader, nil, &statuses); err != nil {
		return err
	}
	if len(statuses) != 1 || statuses[0].ID != d.Status.ID || statuses[0].State != "success" {
		return errConflict
	}
	writer, err := s.gh.token(ctx, "write", r.ID)
	if err != nil {
		return err
	}
	parents := []string{snapshot}
	if previous != "" {
		parents = []string{previous, snapshot}
	}
	sha, err := s.gh.createObject(ctx, r, writer, "commits", map[string]any{
		"tree": c.Tree.SHA, "parents": parents, "message": fmt.Sprintf("Deploy %s\n\nCode: %s\nSnapshot: %s", scope, code, snapshot),
	})
	if err != nil {
		return err
	}
	if previous == "" {
		return s.gh.createRef(ctx, r, writer, branch, sha)
	}
	r.WriteBranch = branch
	return s.gh.fastForward(ctx, r, writer, sha)
}
