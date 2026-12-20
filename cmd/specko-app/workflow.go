package main

import (
	"context"
	"errors"
	"slices"
	"strings"
)

const checkpointLimit = 200

type service struct {
	approvalKey []byte
	cfg         config
	gh          github
}

type appRead struct {
	Code string `json:"code" jsonschema:"Exact application commit SHA"`
	Path string `json:"path" jsonschema:"Path to a small UTF-8 file"`
}

type loreRead struct {
	Code        string `json:"code,omitempty" jsonschema:"Exact application SHA; mutually exclusive with environment"`
	Environment string `json:"environment,omitempty" jsonschema:"Specko deployment environment; mutually exclusive with code"`
	Path        string `json:"path" jsonschema:"Path to a Lore Markdown file"`
}

type readResult struct {
	Code        string `json:"code"`
	Revision    string `json:"revision"`
	Path        string `json:"path"`
	Text        string `json:"text"`
	Deployment  string `json:"deployment,omitempty"`
	Publication string `json:"publication,omitempty"`
}

func (s service) readApp(ctx context.Context, in appRead) (readResult, error) {
	out := readResult{Path: in.Path, Code: in.Code, Revision: in.Code}
	if !safePath(in.Path) || !shaPattern.MatchString(in.Code) {
		return out, errors.New("provide a valid path and exact application SHA")
	}
	r := s.cfg.Application
	token, err := s.gh.token(ctx, "read", r.ID)
	if err != nil {
		return out, err
	}
	if _, err = s.gh.commit(ctx, r, token, in.Code); err != nil {
		return out, err
	}
	out.Text, err = s.gh.file(ctx, r, token, in.Code, in.Path)
	return out, err
}

func (s service) trailer(sha string) string {
	return "Specko-Code: " + s.cfg.Project + "/" + s.cfg.Component + "@" + sha
}

func (s service) checkpoint(ctx context.Context, token, code string) (string, error) {
	r := s.cfg.Lore
	tip, err := s.gh.ref(ctx, r, token, r.ReadBranch)
	if err != nil {
		return "", err
	}
	for range checkpointLimit {
		c, err := s.gh.commit(ctx, r, token, tip)
		if err != nil {
			return "", err
		}
		if slices.Contains(strings.Split(c.Message, "\n"), s.trailer(code)) {
			return c.SHA, nil
		}
		if len(c.Parents) == 0 {
			return "", errors.New("no exact checkpoint on the configured Lore branch")
		}
		tip = c.Parents[0].SHA
	}
	return "", errors.New("exact checkpoint not found within hosted first-parent search limit; use the local CLI for deeper history")
}

func releaseRecord(c commit, title string) (code, snapshot string, err error) {
	lines := strings.Split(strings.TrimSpace(c.Message), "\n")
	if len(c.Parents) < 1 || len(c.Parents) > 2 || len(lines) != 4 || lines[0] != title ||
		lines[1] != "" || !strings.HasPrefix(lines[2], "Code: ") ||
		lines[3] != "Snapshot: "+c.Parents[len(c.Parents)-1].SHA {
		return "", "", errors.New("invalid Specko release record")
	}
	code = strings.TrimPrefix(lines[2], "Code: ")
	snapshot = c.Parents[len(c.Parents)-1].SHA
	if !shaPattern.MatchString(code) || !shaPattern.MatchString(snapshot) {
		return "", "", errors.New("invalid Specko release revision")
	}
	return code, snapshot, nil
}

func (s service) release(ctx context.Context, token, env string) (readResult, error) {
	var out readResult
	scope := s.cfg.Project + "/" + s.cfg.Component + "/" + env
	r := s.cfg.Lore
	deploy, err := s.gh.ref(ctx, r, token, "specko-env/"+scope)
	if err != nil {
		return out, err
	}
	commit, err := s.gh.commit(ctx, r, token, deploy)
	if err != nil {
		return out, err
	}
	out.Code, out.Revision, err = releaseRecord(commit, "Deploy "+scope)
	if err != nil {
		return out, err
	}
	out.Deployment = deploy
	pub, err := s.gh.ref(ctx, r, token, "specko-pub/"+scope)
	if errors.Is(err, errRefMissing) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	commit, err = s.gh.commit(ctx, r, token, pub)
	if err != nil {
		return out, err
	}
	title, _, _ := strings.Cut(commit.Message, "\n")
	expected := "Publish " + scope + " for "
	if !strings.HasPrefix(title, expected) || !shaPattern.MatchString(strings.TrimPrefix(title, expected)) {
		return out, errors.New("invalid Specko publication record")
	}
	// An earlier publication cannot override a new deployment or rollback.
	if title != expected+deploy {
		return out, nil
	}
	code, rev, err := releaseRecord(commit, title)
	if err != nil {
		return out, err
	}
	if code != out.Code {
		return out, errors.New("publication code does not match the deployment")
	}
	out.Publication, out.Revision = pub, rev
	return out, nil
}

func (s service) readLore(ctx context.Context, in loreRead) (readResult, error) {
	var out readResult
	if !safePath(in.Path) || !strings.HasSuffix(in.Path, ".md") || (in.Code == "") == (in.Environment == "") ||
		(in.Code != "" && !shaPattern.MatchString(in.Code)) || (in.Environment != "" && !idPattern.MatchString(in.Environment)) {
		return out, errors.New("provide a Markdown path and either an exact application SHA or one environment")
	}
	r := s.cfg.Lore
	a := s.cfg.Application
	token, err := s.gh.token(ctx, "read", r.ID, a.ID)
	if err != nil {
		return out, err
	}
	if in.Environment != "" {
		out, err = s.release(ctx, token, in.Environment)
	} else {
		out.Code = in.Code
		out.Revision, err = s.checkpoint(ctx, token, in.Code)
	}
	if err != nil {
		return out, err
	}
	if _, err = s.gh.commit(ctx, a, token, out.Code); err != nil {
		return out, err
	}
	if in.Environment != "" {
		snapshot, err := s.gh.commit(ctx, r, token, out.Revision)
		if err != nil {
			return out, err
		}
		if !slices.Contains(strings.Split(snapshot.Message, "\n"), s.trailer(out.Code)) {
			return out, errors.New("release snapshot is not an exact checkpoint for the application revision")
		}
	}
	out.Path = in.Path
	out.Text, err = s.gh.file(ctx, r, token, out.Revision, in.Path)
	return out, err
}

type headInput struct {
	Repository string `json:"repository" jsonschema:"application or lore"`
	ForWrite   bool   `json:"for_write,omitempty" jsonschema:"Inspect configured write branch instead of read branch"`
}

type headOutput struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Head       string `json:"head"`
}

func (s service) head(ctx context.Context, in headInput) (headOutput, error) {
	var out headOutput
	r := s.cfg.Application
	switch in.Repository {
	case "application":
	case "lore":
		r = s.cfg.Lore
	default:
		return out, errors.New("choose application or lore")
	}
	br := r.ReadBranch
	if in.ForWrite {
		br = r.WriteBranch
	}
	if br == "" {
		return out, errors.New("writes are disabled for this repository")
	}
	tok, err := s.gh.token(ctx, "read", r.ID)
	if err != nil {
		return out, err
	}
	sha, err := s.gh.ref(ctx, r, tok, br)
	return headOutput{Repository: in.Repository, Branch: br, Head: sha}, err
}
