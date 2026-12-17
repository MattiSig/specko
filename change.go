package main

import (
	"errors"
	"fmt"
	"strings"
)

func (w workspace) target() (string, error) {
	name, err := w.app.branch()
	if err != nil || w.ID == "" {
		return name, err
	}
	if strings.HasPrefix(name, "specko-change/") {
		return "", errors.New("reserved branch prefix specko-change/")
	}
	args := []string{"config", "--local", "--get", "branch." + name + ".speckoChange"}
	ok, err := w.docs.check(args...)
	if !ok {
		return name, err
	}
	change, err := w.docs.git(args...)
	if err != nil {
		return "", err
	}
	if !validID.MatchString(change) {
		return "", errors.New("invalid local change binding")
	}
	return "specko-change/" + w.project + "/" + change, nil
}

func (w workspace) change(args []string) error {
	if w.ID == "" {
		return errors.New("shared changes require specko.yml")
	}
	name, err := w.app.branch()
	if err != nil {
		return err
	}
	target, err := w.target()
	if err != nil {
		return err
	}
	key := "branch." + name + ".speckoChange"
	if len(args) == 1 && args[0] == "status" {
		current, err := w.docs.branch()
		if err != nil {
			return err
		}
		fmt.Printf("%s %s -> %s/%s (checked out: %s)\n", w.key(), name, w.ID, target, current)
		if target != name && target == current {
			return w.docs.print("log", "--first-parent", "--format=%h %(trailers:key=Specko-Code,valueonly,unfold)", "--grep=^Specko-Code: ", "HEAD")
		}
		return nil
	}
	if err := w.docs.clean(); err != nil {
		return err
	}
	if len(args) == 1 && args[0] == "leave" {
		if target == name {
			return errors.New("no active change")
		}
		if _, err := w.docs.git("config", "--local", "--unset", key); err != nil {
			return err
		}
		// Preserve the shared branch even if there is no corresponding local branch.
		return w.follow(target)
	}
	if len(args) != 2 || !validID.MatchString(args[1]) || (args[0] != "create" && args[0] != "join") {
		return errors.New("use change create ID, join ID, status or leave")
	}
	if target != name {
		return errors.New("leave the current change first")
	}
	id := args[1]
	branch := "specko-change/" + w.project + "/" + id
	if w.Remote != "" {
		if _, err := w.docs.git("fetch", "--prune", "origin"); err != nil {
			return err
		}
	}
	local, err := w.docs.lookup("refs/heads/" + branch)
	if err != nil {
		return err
	}
	upstream, err := w.docs.lookup("refs/remotes/origin/" + branch)
	if err != nil {
		return err
	}
	if args[0] == "create" {
		if local != "" || upstream != "" {
			return errors.New("change already exists: use change join")
		}
		if _, err := w.docs.resolve("HEAD"); err != nil {
			return errors.New("checkpoint the base before creating a change")
		}
		if err := w.docs.print("switch", "-c", branch); err != nil {
			return err
		}
	} else {
		if local == "" && upstream == "" {
			return errors.New("change unavailable: sync it from the creating checkout first")
		}
		if local != "" {
			if err := w.docs.print("switch", "--", branch); err != nil {
				return err
			}
			if upstream != "" {
				if _, err := w.docs.git("merge", "--ff-only", upstream); err != nil {
					return err
				}
			}
		} else if err := w.docs.print("switch", "-c", branch, upstream); err != nil {
			return err
		}
	}
	_, err = w.docs.git("config", "--local", key, id)
	return err
}
