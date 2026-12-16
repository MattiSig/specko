# 🦎 Specko

Keep specs, decisions and runbooks in step with your code. Fix a paragraph without pushing another application commit.

Specko is a local-first CLI. It keeps an ordinary Git repository in `.specko/` inside each application worktree. A checkpoint records the application commit that the documents describe. Work offline or share with a team using a separate Git remote. No account, daemon or hosted service required.

**Early preview** · Python 3.10+ · Git 2.31+ · Apache-2.0

## Try it

Install from source with pipx, or run `python -m pip install .` inside a virtual environment from this repository.

```sh
pipx install git+https://github.com/MattiSig/specko.git
```

From an application repository with a commit and a configured Git identity, run these commands on your main branch.

```sh
specko init
mkdir -p .specko/specs
echo '# Invitations' > .specko/specs/invitations.md
specko status
specko checkpoint -m "Describe invitations"
specko show HEAD specs/invitations.md
git status --short
```

Specko adds a local exclusion to Git's info/exclude when needed. It leaves tracked files alone. Every checkpoint captures **all non-ignored changes** in the companion, including deletions. Review them first. Keep secrets and customer conversations out of it.

## Follow a feature

```sh
git switch -c feature/expiry
specko switch --from main
# Implement the feature and commit your application changes first.
echo 'Invitations expire after 24 hours.' >> .specko/specs/invitations.md
specko checkpoint -m "Specify expiry"
specko diff main HEAD
```

Use `specko switch` after switching back to an existing application branch. If you have unfinished edits, go back to the original branch and checkpoint them first. The CLI installs no hooks. Checkpoint explicitly after a rebase, squash or merge. For unchanged docs, an empty checkpoint links the new code SHA to the same content.

## Share through Git

On a machine with Git, create a separate bare repository. Use a private remote for internal docs, even when your application is public.

```sh
git init --bare -b main "$HOME/knowledge.git"
# From the application root, on main with the matching knowledge branch
git -C .specko remote add origin "$HOME/knowledge.git"
specko sync
```

In another application clone on the same machine, start on main and run `specko init --remote "$HOME/knowledge.git"`. Across machines use your trusted SSH URL instead of that path. Your Git server controls access. Sync each branch you want to share.

## Record a rollout

After a successful deployment, from a synced knowledge branch, run:

```sh
specko deploy "$DEPLOYED_SHA" --env production
git -C .specko log --first-parent --oneline specko-env/production
```

Use the exact deployed application SHA. No tag needed. This records the rollout and pushes its knowledge history if origin exists. It never deploys the application. The same command with an older SHA records a rollback. Use a single ordered deployment writer per environment.

Read the [CLI contract and recovery guide](docs/cli.md) before a team pilot. Try `specko crawl` in a true-color terminal for the mascot.

## Contributing

Run `python3 -m unittest discover -s tests -v` from this checkout. The tests use temporary repositories and a local bare remote. Keep the core usable with plain Git and no network service.
