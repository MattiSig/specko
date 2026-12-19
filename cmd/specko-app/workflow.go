package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxFileBytes = 128 << 10
const maxBatchBytes = 256 << 10
const maxFiles = 16
const checkpointLimit = 200

var (
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	slugPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9_.-]{1,100}$`)
	partPattern = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)
)

type repository struct {
	Name                   string   `json:"name"`
	ID                     int64    `json:"id"`
	ReadBranch             string   `json:"read_branch"`
	WriteBranch            string   `json:"write_branch,omitempty"`
	WritePrefixes          []string `json:"write_prefixes,omitempty"`
	WritePaths             []string `json:"write_paths,omitempty"`
	AllowWriteToReadBranch bool     `json:"allow_write_to_read_branch,omitempty"`
}

type config struct {
	AppID          string     `json:"app_id"`
	InstallationID int64      `json:"installation_id"`
	Project        string     `json:"project"`
	Component      string     `json:"component"`
	Application    repository `json:"application"`
	Lore           repository `json:"lore"`
}

func safePath(p string) bool {
	if len(p) == 0 || len(p) > 512 {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if !partPattern.MatchString(part) || strings.HasSuffix(part, ".") || strings.HasSuffix(strings.ToLower(part), ".lock") {
			return false
		}
	}
	return true
}
func safeBranch(b string) bool {
	return safePath(b) && !strings.Contains(b, "..") && !strings.HasPrefix(b, "-") &&
		!strings.HasPrefix(b, "specko-env/") && !strings.HasPrefix(b, "specko-pub/")
}
func textBytes(b []byte) bool {
	return utf8.Valid(b) && !strings.ContainsRune(string(b), 0)
}

func (c config) validate() error {
	if c.AppID == "" || len(c.AppID) > 100 || c.InstallationID <= 0 || !idPattern.MatchString(c.Project) || !idPattern.MatchString(c.Component) {
		return errors.New("configure the GitHub App ID, installation ID, Specko project and component")
	}
	if strings.EqualFold(c.Application.Name, c.Lore.Name) || c.Application.ID == c.Lore.ID {
		return errors.New("application and lore must be different repositories")
	}
	appOwner, _, _ := strings.Cut(c.Application.Name, "/")
	loreOwner, _, _ := strings.Cut(c.Lore.Name, "/")
	if !strings.EqualFold(appOwner, loreOwner) {
		return errors.New("this server uses one installation; select repositories under the same owner")
	}
	for _, r := range []repository{c.Application, c.Lore} {
		_, name, _ := strings.Cut(r.Name, "/")
		if !slugPattern.MatchString(r.Name) || !partPattern.MatchString(name) || name == "." || name == ".." || r.ID <= 0 || !safeBranch(r.ReadBranch) {
			return errors.New("configure valid repository names, numeric IDs and read branches")
		}
		if r.WriteBranch == "" {
			if len(r.WritePrefixes)+len(r.WritePaths) > 0 || r.AllowWriteToReadBranch {
				return errors.New("write settings require a write branch")
			}
			continue
		}
		if !safeBranch(r.WriteBranch) || (r.WriteBranch == r.ReadBranch && !r.AllowWriteToReadBranch) ||
			(r.WriteBranch != r.ReadBranch && r.AllowWriteToReadBranch) || len(r.WritePrefixes)+len(r.WritePaths) == 0 {
			return errors.New("writes require an allowed branch and file scopes; writing to the read branch must be explicitly permitted")
		}
		for _, p := range r.WritePrefixes {
			if !strings.HasSuffix(p, "/") || !safePath(strings.TrimSuffix(p, "/")) {
				return errors.New("write prefixes must be valid directory paths ending in /")
			}
		}
		for _, p := range r.WritePaths {
			if !safePath(p) {
				return errors.New("write paths must be valid exact file paths")
			}
		}
	}
	return nil
}

type service struct {
	cfg config
	gh  github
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
	if title != expected+deploy {
		return out, nil
	} // Earlier publication cannot override a new deployment or rollback.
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
	return headOutput{in.Repository, br, sha}, err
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
		allowed := slices.Contains(r.WritePaths, f.Path)
		for _, p := range r.WritePrefixes {
			allowed = allowed || strings.HasPrefix(f.Path, p)
		}
		key := strings.ToLower(f.Path)
		if !allowed || !safePath(f.Path) || seen[key] || (lore && !strings.HasSuffix(f.Path, ".md")) ||
			len(f.Text) > maxFileBytes || total > maxBatchBytes || !textBytes([]byte(f.Text)) {
			return errors.New("file paths, type or size are outside the configured write scope")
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

func (s service) writeRepo(ctx context.Context, r repository, in writeInput, code string) (writeResult, error) {
	var out writeResult
	lore := code != ""
	if err := checkWrite(r, in, lore); err != nil {
		return out, err
	}
	if lore {
		a := s.cfg.Application
		if !shaPattern.MatchString(code) {
			return out, errors.New("an exact application SHA is required for a Lore checkpoint")
		}
		read, err := s.gh.token(ctx, "read", a.ID)
		if err != nil {
			return out, err
		}
		if _, err = s.gh.commit(ctx, a, read, code); err != nil {
			return out, err
		}
	}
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
	base := "/repos/" + r.Name + "/git/"
	tree := parent.Tree.SHA
	if len(in.Files) > 0 {
		entries := make([]map[string]string, 0, len(in.Files))
		trees := make(map[string]gitTree)
		for _, f := range in.Files {
			mode, err := s.gh.fileMode(ctx, r, token, tree, f.Path, trees)
			if err != nil {
				return out, err
			}
			entries = append(entries, map[string]string{"path": f.Path, "mode": mode, "type": "blob", "content": f.Text})
		}
		var result struct {
			SHA string `json:"sha"`
		}
		err = s.gh.api(ctx, http.MethodPost, base+"trees", token, map[string]any{"base_tree": tree, "tree": entries}, &result)
		if err != nil {
			return out, err
		}
		if !shaPattern.MatchString(result.SHA) {
			return out, errors.New("GitHub did not return a valid tree")
		}
		tree = result.SHA
	}
	message := in.Message
	if lore {
		message = fmt.Sprintf("%s\n\n%s", message, s.trailer(code))
	}
	var result struct {
		SHA string `json:"sha"`
	}
	err = s.gh.api(ctx, http.MethodPost, base+"commits", token, map[string]any{"tree": tree, "parents": []string{head}, "message": message}, &result)
	if err != nil {
		return out, err
	}
	if !shaPattern.MatchString(result.SHA) {
		return out, errors.New("GitHub did not return a valid commit")
	}
	err = s.gh.api(ctx, http.MethodPatch, base+"refs/heads/"+r.WriteBranch, token, map[string]any{"sha": result.SHA, "force": false}, nil)
	if err != nil {
		return out, err
	}
	return writeResult{r.Name, r.WriteBranch, result.SHA, code}, nil
}
