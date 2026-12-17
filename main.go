// Specko keeps a separate Git history for product knowledge.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const usage = `Specko · Git-backed product knowledge

  specko pull                        Fetch and fast-forward without pushing
  specko watch [--interval 1m]       Periodically pull a clean checkout
  specko path                        Print the external knowledge directory
  specko migrate                     Move an existing nested workspace outside the app
  specko init [--remote URL]         Create or fetch the knowledge workspace
  specko change create|join ID        Share knowledge across app branches
  specko change status|leave          Inspect or detach a change
  specko status                      Inspect code and knowledge branches
  specko checkpoint -m MESSAGE       Bind all knowledge changes to HEAD
  specko switch [--from BRANCH]      Follow the application branch
  specko sync                        Fast-forward and push the current branch
  specko show [REV [PATH]]           List or read files from an exact checkpoint
  specko diff BEFORE [AFTER]         Compare checkpoints (AFTER defaults to HEAD)
  specko deployments NAME            List project deployment pins in this source
  specko publish --env NAME          Publish a synced correction for deployed HEAD
  specko publication --env NAME      Inspect deployment and effective knowledge
  specko deploy REV --env NAME       Record a rollout or rollback
  specko index                       Index local Markdown (no init required)
  specko search QUERY                Find relevant sections
  specko context TASK                Include linked evidence and invariants
  specko read PATH                   Read indexed sections
  specko related PATH                Follow links and requirement references
  specko mcp                         Serve read-only tools over stdio
  Projects: --source ID selects one configured knowledge repo
  Retrieval options: --rev REV | --env NAME, --help-dir DIR --budget N --limit N --line N --json
  specko crawl                       Watch Specko cross the terminal`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "specko:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" ||
		(len(args) == 2 && (args[1] == "--help" || args[1] == "-h")) {
		fmt.Println(usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	if cmd == "crawl" && len(args) == 0 {
		return crawl()
	}
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_NAMESPACE"} {
		if _, ok := os.LookupEnv(key); ok {
			return fmt.Errorf("unset %s before running Specko", key)
		}
	}
	root, err := repo(".").git("rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	app := repo(root)
	p, err := config(app)
	if err != nil {
		return fmt.Errorf("specko.yml: %w", err)
	}
	if cmd == "watch" {
		return watch(app, p, args)
	}
	return projectRun(app, p, cmd, args)
}

func (w workspace) execute(cmd string, args []string) error {
	app, docs := w.app, w.docs
	if cmd == "change" {
		return w.change(args)
	}
	if cmd == "init" {
		remote, err := option(args, "--remote")
		if err != nil {
			return err
		}
		return initWorkspace(app, docs, remote)
	}
	if !isDir(string(docs)) || !isDir(filepath.Join(string(docs), ".git")) {
		return errors.New("run specko init from the application first")
	}
	switch cmd {
	case "path":
		if len(args) == 0 {
			fmt.Println(docs)
			return nil
		}
	case "status":
		if len(args) == 0 {
			code, err := app.git("status", "--short", "--branch")
			if err != nil {
				return err
			}
			fmt.Println("Code:", strings.SplitN(code, "\n", 2)[0])
			fmt.Print("Knowledge: ")
			return docs.print("status", "--short", "--branch")
		}
	case "checkpoint":
		if len(args) == 2 && (args[0] == "-m" || args[0] == "--message") {
			return w.checkpoint(args[1])
		}
	case "switch":
		base, err := option(args, "--from")
		if err != nil {
			return err
		}
		return w.follow(base)
	case "sync", "pull":
		if len(args) == 0 {
			name, err := w.matching()
			if err != nil {
				return err
			}
			return docs.sync(name, cmd == "sync" && !w.Readonly)
		}
	case "show":
		if len(args) <= 2 {
			rev := "HEAD"
			if len(args) > 0 {
				rev = args[0]
			}
			id, err := w.snapshot(rev)
			if err != nil {
				return err
			}
			if len(args) == 2 {
				return docs.print("cat-file", "blob", id+":"+args[1])
			}
			return docs.print("ls-tree", "-r", "--name-only", id)
		}
	case "diff":
		if len(args) == 1 {
			args = append(args, "HEAD")
		}
		if len(args) == 2 {
			before, err := w.snapshot(args[0])
			if err != nil {
				return err
			}
			after, err := w.snapshot(args[1])
			if err != nil {
				return err
			}
			return docs.print("diff", before, after, "--")
		}
	case "publish", "publication":
		return w.publication(cmd, args)
	case "deployments":
		if len(args) == 1 {
			return w.deployments(args[0])
		}
	case "deploy":
		pinned := ""
		if len(args) == 5 && args[3] == "--snapshot" && args[4] != "" {
			pinned = args[4]
			args = args[:3]
		}
		if len(args) == 3 {
			if args[1] == "--env" {
				return w.deploy(args[0], args[2], pinned)
			}
			if args[0] == "--env" {
				return w.deploy(args[2], args[1], pinned)
			}
		}
	}
	return fmt.Errorf("invalid command or arguments for %q\n%s", cmd, usage)
}

func option(args []string, key string) (string, error) {
	if len(args) == 0 {
		return "", nil
	}
	if len(args) == 2 && args[0] == key && args[1] != "" {
		return args[1], nil
	}
	return "", fmt.Errorf("expected %s VALUE", key)
}

func isDir(path string) bool {
	s, err := os.Lstat(path)
	return err == nil && s.IsDir()
}
