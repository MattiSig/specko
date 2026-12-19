package main

import (
	"context"
	"errors"
	"net/http"
)

type blobChange struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

func (g github) createTree(ctx context.Context, r repository, token, base string, files []changeFile) (string, error) {
	// Empty checkpoints reuse the parent tree.
	if len(files) == 0 {
		return base, nil
	}
	trees := make(map[string]gitTree)
	entries := make([]blobChange, 0, len(files))
	for _, file := range files {
		mode, err := g.fileMode(ctx, r, token, base, file.Path, trees)
		if err != nil {
			return "", err
		}
		entries = append(entries, blobChange{Path: file.Path, Mode: mode, Type: "blob", Content: file.Text})
	}
	input := struct {
		Base string       `json:"base_tree"`
		Tree []blobChange `json:"tree"`
	}{Base: base, Tree: entries}
	return g.createObject(ctx, r, token, "trees", input)
}

func (g github) createCommit(ctx context.Context, r repository, token, parent, tree, message string) (string, error) {
	input := struct {
		Tree    string   `json:"tree"`
		Parents []string `json:"parents"`
		Message string   `json:"message"`
	}{Tree: tree, Parents: []string{parent}, Message: message}
	return g.createObject(ctx, r, token, "commits", input)
}

func (g github) createObject(ctx context.Context, r repository, token, resource string, input any) (string, error) {
	var result struct {
		SHA string `json:"sha"`
	}
	if err := g.api(ctx, http.MethodPost, "/repos/"+r.Name+"/git/"+resource, token, input, &result); err != nil {
		return "", err
	}
	if !shaPattern.MatchString(result.SHA) {
		return "", errors.New("GitHub returned an invalid object SHA")
	}
	return result.SHA, nil
}

func (g github) fastForward(ctx context.Context, r repository, token, sha string) error {
	input := struct {
		SHA   string `json:"sha"`
		Force bool   `json:"force"`
	}{SHA: sha, Force: false}
	return g.api(ctx, http.MethodPatch, "/repos/"+r.Name+"/git/refs/heads/"+r.WriteBranch, token, input, nil)
}
