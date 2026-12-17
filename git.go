package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

type repo string

func (r repo) command(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = string(r)
	return cmd
}

func (r repo) git(args ...string) (string, error) {
	out, err := r.command(args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func (r repo) print(args ...string) error {
	cmd := r.command(args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

// For Git predicates, exit status 1 means false. Other failures must stop the operation.
func (r repo) check(args ...string) (bool, error) {
	err := r.command(args...).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("git %s: %w", args[0], err)
	}
	return true, nil
}

func (r repo) resolve(ref string) (string, error) {
	return r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func (r repo) lookup(ref string) (string, error) {
	ok, err := r.check("show-ref", "--verify", "--quiet", ref)
	if !ok {
		return "", err
	}
	return r.resolve(ref)
}

func (r repo) branch() (string, error) {
	ref, err := r.git("symbolic-ref", "-q", "HEAD")
	if err != nil {
		return "", errors.New("switch to a named branch first")
	}
	name := strings.TrimPrefix(ref, "refs/heads/")
	if name == "specko-pub" || strings.HasPrefix(name, "specko-pub/") {
		return "", errors.New("specko-pub is reserved for publication history")
	}
	if name == "specko-env" || strings.HasPrefix(name, "specko-env/") {
		return "", errors.New("specko-env is reserved for deployment history")
	}
	return name, nil
}

func (w workspace) matching() (string, error) {
	docs := w.docs
	name, err := w.target()
	if err != nil {
		return "", err
	}
	other, err := docs.branch()
	if err != nil {
		return "", err
	}
	if name != other {
		return "", errors.New("branch mismatch: run specko switch or return to the original branch")
	}
	return name, nil
}
