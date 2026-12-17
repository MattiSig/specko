# Working on Specko

Build with Go 1.25 or newer. Run go test ./... and go vet ./... before publishing a change. Keep the CLI usable with ordinary Git and no hosted service.

Run go build -o specko . and inspect specko.yml. From a fresh checkout run ./specko init, then ./specko status. Use ./specko context "your task" to find the relevant requirements. Locate the external public companion with ./specko path --source lore. Its public roadmap contains proposals as well as shipped behavior. Check the code and tests.

After switching application branches, use ./specko switch --from main for a new knowledge branch or ./specko switch for an existing one. For cross-repository work see docs/projects.md. Keep stable requirement IDs. Update only the affected sections and verification examples. Keep tracked bootstrap docs accurate.

Review git -C "$(./specko path --source lore)" status and diff before checkpointing. Commit code first. Use ./specko checkpoint -m "Describe the user-visible change" to bind the docs. Publish only to an authorized remote and review the resulting commit. All files and metadata pushed to lore are public. Keep credentials, customer material and private operational details out of it.
