package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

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

type syncConfig struct {
	Paths       []string `json:"paths"`
	Prefixes    []string `json:"prefixes"`
	Environment string   `json:"environment,omitempty"`
}

type config struct {
	Sync           *syncConfig `json:"sync,omitempty"`
	AppID          string      `json:"app_id"`
	InstallationID int64       `json:"installation_id"`
	Project        string      `json:"project"`
	Component      string      `json:"component"`
	Application    repository  `json:"application"`
	Lore           repository  `json:"lore"`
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
		!strings.HasPrefix(b, "specko-approved/") && !strings.HasPrefix(b, "specko-env/") && !strings.HasPrefix(b, "specko-pub/")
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
	if err := c.Application.validate(); err != nil {
		return fmt.Errorf("application: %w", err)
	}
	if err := c.Lore.validate(); err != nil {
		return fmt.Errorf("lore: %w", err)
	}
	if c.Sync != nil {
		if c.Sync.Environment != "" && !idPattern.MatchString(c.Sync.Environment) {
			return errors.New("invalid sync environment")
		}
		if err := c.syncTarget().validate(); err != nil {
			return fmt.Errorf("sync: %w", err)
		}
	}
	return nil
}

// Sync permissions are independent of MCP writes.
func (c config) syncTarget() repository {
	r := c.Lore
	r.WriteBranch = r.ReadBranch
	r.AllowWriteToReadBranch = true
	r.WritePaths = c.Sync.Paths
	r.WritePrefixes = c.Sync.Prefixes
	return r
}

func (r repository) validate() error {
	_, name, _ := strings.Cut(r.Name, "/")
	if !slugPattern.MatchString(r.Name) || !partPattern.MatchString(name) || r.ID <= 0 || !safeBranch(r.ReadBranch) {
		return errors.New("configure valid repository names, numeric IDs and read branches")
	}
	if r.WriteBranch == "" {
		if len(r.WritePrefixes)+len(r.WritePaths) > 0 || r.AllowWriteToReadBranch {
			return errors.New("write settings require a write branch")
		}
		return nil
	}
	if !safeBranch(r.WriteBranch) || len(r.WritePrefixes)+len(r.WritePaths) == 0 {
		return errors.New("writes require a valid branch and at least one path or prefix")
	}
	if (r.WriteBranch == r.ReadBranch) != r.AllowWriteToReadBranch {
		return errors.New("set allow_write_to_read_branch only when writing to the read branch")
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
	return nil
}

func readConfig(path string) (config, error) {
	var c config
	f, err := os.Open(path)
	if err != nil {
		return c, errors.New("cannot open server configuration")
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil || len(b) > 64<<10 {
		return c, errors.New("invalid or oversized server configuration")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err = d.Decode(&c); err != nil || d.Decode(new(any)) != io.EOF {
		return c, errors.New("configuration must be a single valid JSON object with supported fields")
	}
	return c, c.validate()
}
