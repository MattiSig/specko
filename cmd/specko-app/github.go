package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const gitHubAPI = "https://api.github.com"

var (
	errRefMissing = errors.New("GitHub resource not found")
	errMissing    = errors.New("GitHub resource is unavailable to this installation")
	errConflict   = errors.New("branch changed or GitHub rejected the update; read the branch head before retrying")
)

type github struct {
	base           string
	client         *http.Client
	appID          string
	installationID int64
	key            *rsa.PrivateKey
}

func parseKey(b []byte) (*rsa.PrivateKey, error) {
	p, rest := pem.Decode(b)
	if p == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, errors.New("expected one GitHub App RSA private key in PEM format")
	}
	var k *rsa.PrivateKey
	if p.Type == "RSA PRIVATE KEY" {
		k, _ = x509.ParsePKCS1PrivateKey(p.Bytes)
	} else if p.Type == "PRIVATE KEY" {
		parsed, _ := x509.ParsePKCS8PrivateKey(p.Bytes)
		k, _ = parsed.(*rsa.PrivateKey)
	}
	if k == nil || k.N.BitLen() < 2048 || k.Validate() != nil {
		return nil, errors.New("invalid GitHub App RSA private key (minimum 2048 bits)")
	}
	return k, nil
}

func newGitHub(c config, key *rsa.PrivateKey) github {
	return github{
		base: gitHubAPI,
		client: &http.Client{
			Timeout:       10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		appID:          c.AppID,
		installationID: c.InstallationID,
		key:            key,
	}
}

func (g github) appJWT() (string, error) {
	now := time.Now().Unix()
	claims, err := json.Marshal(struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}{g.appID, now - 60, now + 8*60})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	unsigned := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	sum := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, g.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("could not authenticate the GitHub App")
	}
	return unsigned + "." + encode(sig), nil
}

// Requests never forward credentials on redirects, and provider response bodies
// are not returned in errors (they may contain private repository data).
func (g github) api(ctx context.Context, method, name, auth string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, g.base+name, body)
	if err != nil {
		return errors.New("invalid GitHub request")
	}
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	req.Header.Set("User-Agent", "Specko-GitHub-App")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return errors.New("GitHub request failed")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return errRefMissing
	case http.StatusForbidden:
		return errMissing
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return errConflict
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("GitHub request failed (HTTP %d)", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20+1))
	if err != nil || len(b) > 2<<20 || json.Unmarshal(b, out) != nil {
		return errors.New("invalid or oversized GitHub response")
	}
	return nil
}

func (g github) token(ctx context.Context, level string, repositories ...int64) (string, error) {
	return g.scopedToken(ctx, map[string]string{"contents": level}, repositories...)
}

func (g github) scopedToken(ctx context.Context, permissions map[string]string, repositories ...int64) (string, error) {
	jwt, err := g.appJWT()
	if err != nil {
		return "", err
	}
	in := struct {
		IDs         []int64           `json:"repository_ids"`
		Permissions map[string]string `json:"permissions"`
	}{repositories, permissions}
	var out struct {
		Token string `json:"token"`
	}
	err = g.api(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", g.installationID), jwt, in, &out)
	if err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("GitHub did not issue an installation token")
	}
	return out.Token, nil
}

type commit struct {
	SHA     string `json:"sha"`
	Message string `json:"message"`
	Tree    struct {
		SHA string `json:"sha"`
	} `json:"tree"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
}

func (g github) commit(ctx context.Context, r repository, token, sha string) (commit, error) {
	var c commit
	if !shaPattern.MatchString(sha) {
		return c, errors.New("a full lowercase Git commit SHA is required")
	}
	err := g.api(ctx, http.MethodGet, "/repos/"+r.Name+"/git/commits/"+sha, token, nil, &c)
	if err == nil && (c.SHA != sha || !shaPattern.MatchString(c.Tree.SHA)) {
		err = errors.New("GitHub returned an unexpected commit")
	}
	return c, err
}

func (g github) ref(ctx context.Context, r repository, token, branch string) (string, error) {
	var z struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	err := g.api(ctx, http.MethodGet, "/repos/"+r.Name+"/git/ref/heads/"+branch, token, nil, &z)
	if err != nil {
		return "", err
	}
	if z.Ref != "refs/heads/"+branch || z.Object.Type != "commit" || !shaPattern.MatchString(z.Object.SHA) {
		return "", errors.New("GitHub returned an unexpected branch reference")
	}
	return z.Object.SHA, nil
}

func (g github) file(ctx context.Context, r repository, token, sha, file string) (string, error) {
	var z struct {
		Type, Encoding, Content string
		Size                    int
	}
	err := g.api(ctx, http.MethodGet, "/repos/"+r.Name+"/contents/"+file+"?ref="+sha, token, nil, &z)
	if err != nil {
		return "", err
	}
	if z.Type != "file" || z.Encoding != "base64" || z.Size < 0 || z.Size > maxFileBytes {
		return "", errors.New("only small text files can be read")
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(z.Content, "\n", ""))
	if err != nil || len(b) != z.Size || !textBytes(b) {
		return "", errors.New("only UTF-8 text files can be read")
	}
	return string(b), nil
}

type treeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

type gitTree struct {
	SHA       string      `json:"sha"`
	Truncated bool        `json:"truncated"`
	Entries   []treeEntry `json:"tree"`
}

// Preserve the mode of an existing file without replacing symlinks,
// submodules, directories or non-directory ancestors with text.
func (g github) fileMode(ctx context.Context, r repository, token, root, file string, cache map[string]gitTree) (string, error) {
	entry, err := g.fileEntry(ctx, r, token, root, file, cache)
	if err != nil {
		return "", err
	}
	if entry.Mode == "" {
		return "100644", nil
	}
	return entry.Mode, nil
}

func (g github) fileEntry(ctx context.Context, r repository, token, root, file string, cache map[string]gitTree) (treeEntry, error) {
	parts := strings.Split(file, "/")
	for i, part := range parts {
		tree, err := g.loadTree(ctx, r, token, root, cache)
		if err != nil {
			return treeEntry{}, err
		}
		index := slices.IndexFunc(tree.Entries, func(entry treeEntry) bool { return entry.Path == part })
		if index < 0 {
			return treeEntry{}, nil
		}
		entry := tree.Entries[index]
		if i == len(parts)-1 {
			if entry.Type != "blob" || (entry.Mode != "100644" && entry.Mode != "100755") {
				return treeEntry{}, errors.New("destination is not a regular file")
			}
			return entry, nil
		}
		if entry.Type != "tree" || entry.Mode != "040000" {
			return treeEntry{}, errors.New("destination ancestor is not a regular directory")
		}
		root = entry.SHA
	}
	return treeEntry{}, errors.New("invalid destination path")
}

func (g github) loadTree(ctx context.Context, r repository, token, sha string, cache map[string]gitTree) (gitTree, error) {
	if tree, ok := cache[sha]; ok {
		return tree, nil
	}
	if !shaPattern.MatchString(sha) {
		return gitTree{}, errors.New("invalid Git tree reference")
	}
	var tree gitTree
	if err := g.api(ctx, http.MethodGet, "/repos/"+r.Name+"/git/trees/"+sha, token, nil, &tree); err != nil {
		return gitTree{}, err
	}
	if tree.SHA != sha || tree.Truncated || tree.Entries == nil {
		return gitTree{}, errors.New("cannot verify the destination tree")
	}
	cache[sha] = tree
	return tree, nil
}
