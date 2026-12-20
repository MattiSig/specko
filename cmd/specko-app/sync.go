package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type pullSide struct {
	Ref  string
	SHA  string
	Repo struct{ ID int64 }
}
type pull struct {
	Number     int
	State      string
	Merged     bool
	MergeSHA   string `json:"merge_commit_sha"`
	Base, Head pullSide
}

func (s service) pullRequest(ctx context.Context, n int) (pull, error) {
	var p pull
	r := s.cfg.Application
	token, err := s.gh.scopedToken(ctx, map[string]string{"pull_requests": "read"}, r.ID)
	if err != nil {
		return p, err
	}
	if err = s.gh.api(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", r.Name, n), token, nil, &p); err != nil {
		return p, err
	}
	if p.Number != n || p.Base.Repo.ID != r.ID || p.Head.Repo.ID != r.ID || p.Base.Ref != r.ReadBranch ||
		!safeBranch(p.Head.Ref) || p.Head.Ref == s.cfg.Lore.ReadBranch || !shaPattern.MatchString(p.Head.SHA) ||
		(p.Merged && (p.State != "closed" || !shaPattern.MatchString(p.MergeSHA))) {
		return p, errors.New("unsupported PR source, base or revision")
	}
	return p, nil
}

type reviewPin struct {
	Code string `json:"code"`
	Base string `json:"base"`
	Lore string `json:"lore"`
}

type comparison struct {
	Pin    reviewPin         `json:"pin"`
	Before map[string]string `json:"before"`
	Files  []changeFile      `json:"files"`
	Target string            `json:"target"`
}

func (s service) approval(n int, pin reviewPin) string {
	// A contributor who can push Lore must not be able to mint a review.
	mac := hmac.New(sha256.New, s.approvalKey)
	fmt.Fprintf(mac, "specko-sync-v1/%d/%d/%s/%s/%d/%s/%s/%s", s.cfg.Application.ID, s.cfg.Lore.ID, s.cfg.Project, s.cfg.Component, n, pin.Code, pin.Base, pin.Lore)
	return fmt.Sprintf("specko-approved/%s/%s/%d/%d/%x", s.cfg.Project, s.cfg.Component, s.cfg.Application.ID, n, mac.Sum(nil))
}

func (g github) createRef(ctx context.Context, r repository, token, branch, sha string) error {
	return g.api(ctx, http.MethodPost, "/repos/"+r.Name+"/git/refs", token, map[string]string{"ref": "refs/heads/" + branch, "sha": sha}, nil)
}

// A comparison is always against immutable commits, even if a branch moves
// during review. Reject incomplete GitHub comparisons instead of guessing.
func (s service) comparison(ctx context.Context, p pull, token, target string) (comparison, error) {
	r := s.cfg.syncTarget()
	var out comparison
	head, err := s.gh.ref(ctx, r, token, p.Head.Ref)
	if err != nil {
		return out, err
	}
	c, err := s.gh.commit(ctx, r, token, head)
	if err != nil {
		return out, err
	}
	if !strings.HasSuffix(strings.TrimSpace(c.Message), "\n"+s.trailer(p.Head.SHA)) {
		return out, errors.New("Lore tip needs an exact component checkpoint")
	}
	var diff struct {
		Base    struct{ SHA string } `json:"merge_base_commit"`
		Total   int                  `json:"total_commits"`
		Commits []struct {
			SHA     string
			Commit  struct{ Message string }
			Parents []struct{ SHA string }
		}
		Files []struct{ Filename, Status, SHA string }
	}
	err = s.gh.api(ctx, http.MethodGet, "/repos/"+r.Name+"/compare/"+target+"..."+head, token, nil, &diff)
	if err != nil {
		return out, err
	}
	base := diff.Base.SHA
	if !shaPattern.MatchString(base) || diff.Total == 0 || diff.Total != len(diff.Commits) || len(diff.Files) > maxFiles {
		return out, errors.New("missing or oversized Lore change")
	}
	prev := base
	for _, item := range diff.Commits {
		if len(item.Parents) != 1 || item.Parents[0].SHA != prev || !shaPattern.MatchString(item.SHA) {
			return out, errors.New("Lore requires a linear review branch")
		}
		for _, line := range strings.Split(item.Commit.Message, "\n") {
			if strings.HasPrefix(line, "Specko-Code:") && !strings.HasPrefix(line, s.trailer("")) {
				return out, errors.New("mixed component history")
			}
		}
		prev = item.SHA
	}
	if prev != head {
		return out, errConflict
	}
	out = comparison{Pin: reviewPin{p.Head.SHA, base, head}, Target: target}
	cache := map[string]gitTree{}
	out.Before = map[string]string{}
	var original commit
	for _, f := range diff.Files {
		if !safePath(f.Filename) || !r.allowsWrite(f.Filename) || !strings.HasSuffix(f.Filename, ".md") || (f.Status != "added" && f.Status != "modified") {
			return out, errors.New("review requires manual integration outside allowed Markdown additions and edits")
		}
		entry, err := s.gh.fileEntry(ctx, r, token, c.Tree.SHA, f.Filename, cache)
		if err != nil || entry.Mode != "100644" || entry.SHA != f.SHA || !shaPattern.MatchString(entry.SHA) {
			return out, errors.New("expected a regular Lore file")
		}
		if f.Status == "modified" {
			if original.SHA == "" {
				original, err = s.gh.commit(ctx, r, token, base)
				if err != nil {
					return out, err
				}
			}
			prior, err := s.gh.fileEntry(ctx, r, token, original.Tree.SHA, f.Filename, cache)
			if err != nil || prior.Mode != "100644" {
				return out, errors.New("expected a regular base file")
			}
			old, err := s.gh.file(ctx, r, token, base, f.Filename)
			if err != nil {
				return out, err
			}
			out.Before[f.Filename] = old
		}
		text, err := s.gh.file(ctx, r, token, head, f.Filename)
		if err != nil {
			return out, err
		}
		out.Files = append(out.Files, changeFile{Path: f.Filename, Text: text})
	}
	err = checkWrite(r, writeInput{ExpectedHead: target, Message: "Sync", Files: out.Files}, true)
	return out, err
}

func (s service) approve(ctx context.Context, n int, review comparison) error {
	r := s.cfg.Lore
	token, err := s.gh.token(ctx, "write", r.ID)
	if err != nil {
		return err
	}
	branch := s.approval(n, review.Pin)
	old, err := s.gh.ref(ctx, r, token, branch)
	if errors.Is(err, errRefMissing) {
		return s.gh.createRef(ctx, r, token, branch, review.Pin.Lore)
	}
	if err != nil {
		return err
	}
	if old != review.Pin.Lore {
		return errConflict
	}
	return nil
}

func (s service) integrate(ctx context.Context, p pull) error {
	if !p.Merged {
		return errors.New("PR is not merged")
	}
	r := s.cfg.syncTarget()
	token, err := s.gh.token(ctx, "read", r.ID)
	if err != nil {
		return err
	}
	target, err := s.gh.ref(ctx, r, token, r.ReadBranch)
	if err != nil {
		return err
	}
	review, compareErr := s.comparison(ctx, p, token, target)
	// A duplicate may arrive after the review branch has been deleted. Walk
	// first parents from the same head used for the non-forced update.
	// Bound requests for PRs without a matching review branch.
	const missingBranchLimit = 10
	tip := target
	for i := 0; ; i++ {
		if i >= checkpointLimit {
			return errors.New("review history too deep")
		}
		c, err := s.gh.commit(ctx, r, token, tip)
		if err != nil {
			return err
		}
		if strings.HasSuffix(strings.TrimSpace(c.Message), "\n"+s.trailer(p.MergeSHA)) {
			return nil
		}
		if compareErr != nil && (!errors.Is(compareErr, errRefMissing) || i+1 >= missingBranchLimit) {
			return compareErr
		}
		if tip == review.Pin.Base || len(c.Parents) == 0 {
			break
		}
		tip = c.Parents[0].SHA
	}
	if compareErr != nil {
		return compareErr
	}
	approved, err := s.gh.ref(ctx, r, token, s.approval(p.Number, review.Pin))
	if err != nil || approved != review.Pin.Lore {
		return errors.New("missing or stale approval")
	}
	if err = s.checkDivergence(ctx, token, review); err != nil {
		return err
	}
	latest, err := s.gh.ref(ctx, r, token, p.Head.Ref)
	if err != nil || latest != approved {
		return errConflict
	}
	msg := fmt.Sprintf("Integrate %s #%d\n\nSpecko-Review: %s %s\n%s", s.cfg.Component, p.Number, review.Pin.Code, approved, s.trailer(p.MergeSHA))
	_, err = s.commitChanges(ctx, r, writeInput{ExpectedHead: target, Message: msg, Files: review.Files})
	return err
}

// Compare blob identities only at the reviewed paths. An unrelated component
// can advance main without invalidating the review.
func (s service) checkDivergence(ctx context.Context, token string, v comparison) error {
	if v.Target == v.Pin.Base {
		return nil
	}
	r := s.cfg.Lore
	cache := map[string]gitTree{}
	entries := map[string]treeEntry{}
	for _, sha := range []string{v.Pin.Base, v.Target} {
		c, err := s.gh.commit(ctx, r, token, sha)
		if err != nil {
			return err
		}
		for _, file := range v.Files {
			e, err := s.gh.fileEntry(ctx, r, token, c.Tree.SHA, file.Path, cache)
			if err != nil {
				return err
			}
			if sha == v.Target && entries[file.Path] != e {
				return errConflict
			}
			entries[file.Path] = e
		}
	}
	return nil
}
