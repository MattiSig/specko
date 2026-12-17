# CLI contract and recovery

These examples use an unconfigured repository. For specko.yml, see [project commands and path conventions](projects.md).

## Ownership

The application owns its code, executable tests and build inputs. The companion owns editorial content. Existing tracked Markdown stays tracked until you deliberately migrate it. Copy a small collection, checkpoint, sync, restore into another clone and compare bytes before considering removal of originals.

Run commands from the application root. Each worktree has an independent companion. A Git identity configured only in the parent repository does not carry over. Configure the companion directly with git -C "$(specko path)" config if necessary.

## Required behavior

- **CLI-01 · Isolation.** Init refuses an existing .specko path. A checkpoint never changes the application index or HEAD. The worktree-specific Git admin directory holds an ID pointing to external storage. See [migration and recovery](storage.md).
- **CLI-02 · Binding.** A companion commit records the full app SHA in a Specko-Code trailer. Show and diff use the newest exact match on the current knowledge branch's first-parent history. A missing match is an error. Repeating a checkpoint on the same SHA preserves the earlier revision in Git history.
- **CLI-03 · Branches.** Checkpoint and sync require matching branch names. Switch selects a local branch, then a fetched remote branch, then an explicitly supplied knowledge base. Start new projects on the default branch. For a new worktree on a feature branch, initialize with the shared remote and use specko switch --from origin/main if the feature has no knowledge branch yet.
- **CLI-04 · Collaboration.** Sync fetches origin, fast-forwards if possible and pushes the current branch without force. Dirty or diverged work requires review. No automatic application merge, conflict resolution or cherry-pick mapping.
- **CLI-05 · Deployments.** Reserve specko-env/* for deployment records. Deploy selects a checkpoint from the current knowledge history, even when the application is detached. With origin configured, the knowledge tip must already be synced. Each event stores the chosen tree, app SHA and checkpoint. Repeating the current application SHA preserves its original selection. Reserve specko-pub/* for [independent publications](publication.md). Inspect the event message for the pinned checkpoint. The first event has the checkpoint as its sole parent, so first-parent logs continue into earlier knowledge history.

## Review and merge

After integrating feature/expiry into application main, switch the companion to main too. Merge the reviewed companion branch separately. Use origin/feature/expiry if the branch only exists on the remote after fetching.

    specko switch
    git -C "$(specko path)" merge --no-ff feature/expiry
    specko checkpoint -m "Bind the integrated expiry behavior"
    specko sync

If a merge conflicts, inspect git -C "$(specko path)" status. Edit the affected files, stage only resolved paths inside the companion, and finish with git -C "$(specko path)" merge --continue. To cancel an in-progress merge use git -C "$(specko path)" merge --abort. Make the binding checkpoint after completing the merge.

If sync stops on divergence, inspect git -C "$(specko path)" log --left-right --oneline HEAD...origin/main. Review and merge origin/main inside the companion, then checkpoint against the correct app revision and sync again. Never force-push to resolve a disagreement.

## Limits

All readers of the companion remote can access its history. Deployment branches also expose the selected checkpoint's ancestors to that remote. Use a separate trusted repository for each access boundary. Back up or push local branches before removing a worktree. There is no background upload, public publishing, hosted login or automatic CI configuration. Verify your workflows ignore the separate repository if they subscribe to organization-wide events.
