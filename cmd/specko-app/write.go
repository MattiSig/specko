package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxFileBytes = 128 << 10
const maxBatchBytes = 256 << 10
const maxFiles = 16

func textBytes(b []byte) bool {
	return utf8.Valid(b) && !bytes.ContainsRune(b, 0)
}

type changeFile struct {
	Path string `json:"path"`
	Text string `json:"text"`
}

type writeInput struct {
	ExpectedHead string       `json:"expected_head" jsonschema:"Exact head of the configured destination branch at review time"`
	Message      string       `json:"message" jsonschema:"One-line commit message"`
	Files        []changeFile `json:"files" jsonschema:"New or replacement contents for allowed text files"`
}

type checkpointInput struct {
	Code  string     `json:"code" jsonschema:"Exact application SHA to bind this checkpoint to"`
	Write writeInput `json:"change"`
}

type writeResult struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Commit     string `json:"commit"`
	Code       string `json:"code,omitempty"`
}

func checkWrite(r repository, in writeInput, lore bool) error {
	if r.WriteBranch == "" {
		return errors.New("writes are disabled for this repository")
	}
	if !shaPattern.MatchString(in.ExpectedHead) || strings.TrimSpace(in.Message) == "" || len(in.Message) > 120 ||
		strings.ContainsAny(in.Message, "\r\n\x00") || strings.Contains(in.Message, "Specko-Code:") {
		return errors.New("provide the exact expected branch head and a one-line nonempty message")
	}
	if len(in.Files) > maxFiles || (!lore && len(in.Files) == 0) {
		return errors.New("invalid number of files")
	}
	seen := map[string]bool{}
	total := 0
	for _, f := range in.Files {
		total += len(f.Text)
		if !safePath(f.Path) || !r.allowsWrite(f.Path) || (lore && !strings.HasSuffix(f.Path, ".md")) {
			return errors.New("file path is outside the configured write scope")
		}
		if len(f.Text) > maxFileBytes || total > maxBatchBytes || !textBytes([]byte(f.Text)) {
			return errors.New("files must be UTF-8 text within the file and batch size limits")
		}
		key := strings.ToLower(f.Path)
		if seen[key] {
			return errors.New("duplicate file path")
		}
		for other := range seen {
			if strings.HasPrefix(other, key+"/") || strings.HasPrefix(key, other+"/") {
				return errors.New("overlapping file paths")
			}
		}
		seen[key] = true
	}
	return nil
}

func (r repository) allowsWrite(path string) bool {
	if slices.Contains(r.WritePaths, path) {
		return true
	}
	for _, prefix := range r.WritePrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func (s service) writeApplication(ctx context.Context, in writeInput) (writeResult, error) {
	r := s.cfg.Application
	if err := checkWrite(r, in, false); err != nil {
		return writeResult{}, err
	}
	return s.commitChanges(ctx, r, in)
}

func (s service) checkpointLore(ctx context.Context, in checkpointInput) (writeResult, error) {
	if !shaPattern.MatchString(in.Code) {
		return writeResult{}, errors.New("an exact application SHA is required for a Lore checkpoint")
	}
	if err := checkWrite(s.cfg.Lore, in.Write, true); err != nil {
		return writeResult{}, err
	}
	app := s.cfg.Application
	token, err := s.gh.token(ctx, "read", app.ID)
	if err != nil {
		return writeResult{}, err
	}
	if _, err := s.gh.commit(ctx, app, token, in.Code); err != nil {
		return writeResult{}, err
	}
	in.Write.Message += "\n\n" + s.trailer(in.Code)
	result, err := s.commitChanges(ctx, s.cfg.Lore, in.Write)
	if err != nil {
		return writeResult{}, err
	}
	result.Code = in.Code
	return result, nil
}

func (s service) commitChanges(ctx context.Context, r repository, in writeInput) (writeResult, error) {
	var out writeResult
	token, err := s.gh.token(ctx, "write", r.ID)
	if err != nil {
		return out, err
	}
	head, err := s.gh.ref(ctx, r, token, r.WriteBranch)
	if err != nil {
		return out, err
	}
	if head != in.ExpectedHead {
		return out, errConflict
	}
	parent, err := s.gh.commit(ctx, r, token, head)
	if err != nil {
		return out, err
	}
	tree, err := s.gh.createTree(ctx, r, token, parent.Tree.SHA, in.Files)
	if err != nil {
		return out, err
	}
	sha, err := s.gh.createCommit(ctx, r, token, head, tree, in.Message)
	if err != nil {
		return out, err
	}
	if err := s.gh.fastForward(ctx, r, token, sha); err != nil {
		return out, err
	}
	return writeResult{Repository: r.Name, Branch: r.WriteBranch, Commit: sha}, nil
}
