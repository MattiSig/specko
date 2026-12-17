# Release a knowledge snapshot

The release unit is the entire selected knowledge source at one checkpoint. A publish changes the default for environment reads, including newly started MCP sessions. It does not host a website, grant access or check editorial approval. Keep separate disclosure boundaries in separate repositories. Protect both specko-env/* and specko-pub/* against unauthorized writes and deletion. Upgrade all readers and writers together. Earlier readers ignore corrections.

## With an application rollout

Keep proposals on a separate branch. Review a checkpoint bound to the exact code revision, sync it and record a successful rollout with the reviewed knowledge commit ID.

    specko deploy "$DEPLOYED_SHA" --env production --snapshot "$KNOWLEDGE_SHA"

Without --snapshot a new rollout selects the newest exact binding on the current first-parent history. Repeating the current application SHA leaves its original selection intact. Rollback uses the same command after restoring the artifact. Pin the known-good checkpoint explicitly, especially when that SHA has later drafts.

## Without an application rollout

Run specko pull and specko publication --env production. Use a named application branch at the reported code SHA and its matching knowledge branch. If development has moved ahead, use a release worktree and base its knowledge branch on the effective snapshot. Keep unrelated draft changes out of that branch.

    specko checkpoint -m "Correct invitation expiry"
    specko sync
    git -C "$(specko path)" rev-parse HEAD
    specko publish --env production
    specko publication --env production

Publishing checks the clean knowledge tip, its exact binding, ancestry from the effective snapshot and synchronization with origin if configured. Use --source ID consistently in multi-source projects. Undo a correction by restoring the desired content and publishing a new checkpoint. The original deployment stays intact.

## Scheduled or guarded publication

Save the reviewed knowledge SHA and the current event ID printed as current= at review time. Have a trusted external scheduler run the following in the same prepared checkout at the chosen time.

    specko publish --env production --snapshot "$KNOWLEDGE_SHA" --if-current "$CURRENT_EVENT"

The command rejects a moved tip or changed effective event. Review again after rejection. Serialize deployments and publications per environment. There is no built-in queue or cross-ref transaction. A concurrent deployment supersedes corrections tied to an earlier event.

## Inspect and refresh

With origin configured, readers use the last fetched remote refs. Run specko pull and restart pinned MCP processes. Offline repositories use local refs. Use specko publication --env production to inspect the last fetched state. It prints the deployment event, original and effective knowledge IDs and current event. The current event is initially the deployment.

Deployment events live at specko-env/ENV and corrections at specko-pub/ENV. For configured projects replace ENV with PROJECT/REPOSITORY/ENV. Inspect each using git log --first-parent on the appropriate branch (prefix origin/ for fetched records). Stop at the first event with one parent, where the knowledge history begins. Each correction identifies its deployment event and stores its knowledge commit as the last parent. A later deployment starts with its own selection even when returning to the same code.
