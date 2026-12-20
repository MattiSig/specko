# Specko Sync

Sync runs inside the open-source [GitHub App](github-app.md). The file-configured process handles one application and its Lore repository. [Railway mode](#railway-and-github-app-registration) can share one installation across components. Git stores files, approval pins and final bindings. A private disk holds pending deliveries. Ordinary GitHub merges work without a hook or a running developer laptop.

## Configure a pilot

Start with two disposable repositories under one installation. Follow the [App setup](github-app.md) for the key, read token and TLS. Enable GitHub webhooks with JSON payloads at `POST /sync/github`. Subscribe to **Pull request** and grant **Pull requests: read** and **Contents: read and write**. The App needs permission to advance Lore's read branch and create approval refs. Protect both against unauthorized writes and force pushes. Scope automation on Lore so approval branches never trigger publishing or deployment.

Optionally subscribe to **Deployment status** and grant **Deployments: read**. Configure one protected GitHub environment using its exact lowercase name. Omit `environment` to disable deployment tracking.

Use this server configuration with real installation and repository IDs. No MCP write settings are necessary.

```json
{
  "app_id": "Iv1.example",
  "installation_id": 12345,
  "project": "team",
  "component": "web",
  "application": {"name": "example/web", "id": 1001, "read_branch": "main"},
  "lore": {"name": "example/lore", "id": 1002, "read_branch": "main"},
  "sync": {
    "paths": ["specs/web.md"],
    "prefixes": ["help/web/"],
    "environment": "production"
  }
}
```

Adding `sync` explicitly permits integration into Lore's read branch for the listed Markdown files and directories. Use disjoint scopes for applications sharing Lore. Keep Lore at least as private as the review evidence it stores. Sync never posts a link or comment to the application PR. Leave out the entire block to retain manual review.

Set these variables outside Git.

- `SPECKO_APP_READ_TOKEN` authenticates the existing MCP reader.
- `SPECKO_WEBHOOK_SECRET` must match GitHub's webhook secret.
- `SPECKO_REVIEW_TOKEN` grants private comparison and approval access. Give it only to trusted reviewers. Rotating it invalidates pending approvals. Use separate random secrets of at least 32 characters each.
- `SPECKO_SYNC_DIR` names a private persistent absolute directory (0700) for this pair. Use one worker process per directory.

Run the Go binary as described in the App setup, or build locally with Docker. Give UID 65532 read access to the mounted config, App key and TLS files. Place the secrets in a restricted environment file. Set up a persistent queue directory owned by UID 65532 with mode 0700.

```sh
docker build -f Dockerfile.sync -t specko-sync:local .
docker run --read-only --env-file /secure/sync.env \
  -v /secure/app:/config:ro -v /secure/queue:/queue \
  -p 8443:8443 specko-sync:local \
  -config /config/app.json -key /config/app.pem -listen :8443 \
  -tls-cert /config/tls.crt -tls-key /config/tls.key
```

The container defaults to `SPECKO_SYNC_DIR=/queue`. Expose only the webhook path to GitHub. Put the review API behind a trusted network boundary. A GitHub App has a single webhook URL. Use a separate registration per pair or route signed deliveries to the correct instance without modifying the request body.

## Review and merge

1. Open a same-repository application PR targeting the configured branch. Push the matching Lore branch with `specko checkpoint -m "Describe the change"` and `specko sync`. A local-only checkpoint is invisible to the server. Keep that branch available until integration. Use an empty checkpoint for a code-only change.
2. Open the private comparison while reviewing the PR. The endpoint reads the current GitHub PR and same-name Lore branch on demand, so edits refresh the comparison without application CI. Review the exact application head, before and after text and pin. The service accepts a linear Lore change with up to 16 regular Markdown additions or edits, 128 KiB per file and 256 KiB total. Forks, mixed components, deletes, renames, incomplete comparisons and conflicts require manual review.
3. Approve the saved pin privately. The server checks the current pair again and writes a keyed approval ref under `specko-approved/` in Lore. This approval is separate from GitHub branch protection. Never automate approval from an untrusted PR job.

```sh
umask 077
review=$(mktemp)
url="https://sync.example.org/sync/review/42"
curl -fsS -H "Authorization: Bearer $SPECKO_REVIEW_TOKEN" "$url" > "$review"
jq . "$review"
# After reviewing the exact revisions above
jq -c .pin "$review" | curl -fsS -H "Authorization: Bearer $SPECKO_REVIEW_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @- "$url"
```

4. Merge normally on GitHub. Closing without merging has no integration effect. On a signed merge delivery the worker rechecks GitHub, approval and target files. It applies the reviewed content over current Lore, preserving unrelated files, then advances the branch without force. The new first-parent checkpoint names the final application SHA, including squash merges. Verify it from a clean main checkout with `specko pull` and `specko show HEAD`. A second delivery must leave one binding.
5. A successful deployment event can record the exact checkpoint under `specko-env/` only after GitHub confirms the latest deployment and status. An earlier success cannot supersede a newer rollout. Merging alone never records deployment. Help publication remains independent.

## Recovery

A 202 means the signed event was saved. A 204 means no work was needed. Check server logs and monitor the queue for `*.failed`. Jobs survive restarts. The worker retries after 15 seconds, one minute and five minutes. GitHub deliveries that never reached the queue need redelivery from the App's webhook history.

After restoring permissions or supplying a missing deployment checkpoint, redeliver the event and verify the binding. Keep failed files private for diagnosis. If review is stale or files conflict after merge, inspect both versions, reconcile the intended files on current Lore and use the CLI to checkpoint the exact merged code revision with normal team review. The hosted history scan is limited to 200 first parents. Never force-push to resolve a conflict. An approval can be withdrawn before integration by deleting its protected approval ref. A later correction to already integrated text uses the regular documentation workflow.

## Railway and GitHub App registration

For one personal GitHub owner with a shared Lore repository, deploy `Dockerfile.railway` behind Railway HTTPS with one replica and persistent storage at `/data`. The process starts as root to initialize the volume directory and runs the service as UID 65532. The GitHub App key and webhook secret live in a private file on the volume. Restrict volume and backup access. Use `/healthz` for liveness, including during setup.

Set `PORT`, `SPECKO_ORIGIN` (the exact public HTTPS origin without a trailing slash), `SPECKO_OWNER_ID` (numeric GitHub user ID), and separate random `SPECKO_APP_READ_TOKEN` and `SPECKO_REVIEW_TOKEN`. Set `SPECKO_PAIRS` to a JSON array with one entry per application, using the example configuration above without app or installation IDs, MCP write access or deployment tracking. Use distinct component names, application IDs and non-overlapping Markdown paths. These components share readers and reviewers. Use separate deployments for different audiences.

Open the public origin as the intended owner. Register the private App on GitHub, return to the service, and install it on only the configured applications and Lore repository. Registration checks the returned owner ID and installation before activating the worker queues. The server verifies access to all configured repository IDs. If a repository was omitted, update GitHub's installation selection and reload the installation callback. Retain the volume across upgrades. Replacing the registration requires a deliberate operator reset.

One webhook at `/sync/github` routes signed deliveries by numeric repository ID. Prefix MCP and review paths with `/components/<component>`, for example `/components/web/sync/review/42`. The hosted MCP endpoints are read-only. The ordinary CLI and file-configured service remain available.
