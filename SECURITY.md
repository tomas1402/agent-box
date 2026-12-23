# Security

## What agent-box protects and what it does not

- A work item's box is born **without credentials**: `boxd` passes it no environment files and refuses
  to publish if it finds a token in its environment or the Docker socket mounted.
- The gates that decide whether a change goes out are run by `boxd` from the host, with the commands it
  copied when it admitted the work item. The agent cannot change them.
- Isolation is that of the runtime you choose: with `runc` it is Docker's; with `runsc` (gVisor) it is
  stronger. agent-box adds no isolation of its own.
- The worktree and the clone's `.git` are mounted writable. An agent can rewrite that repo's local
  history.
- A node with automatic updates only installs versions signed with a key that is on the node and not on
  GitHub. With the account alone nothing gets installed: the person who signs has to approve the change,
  so they have to read what `ops/publicar.sh` shows them.
- The egress firewall (`host/firewall`) is optional and filters by a list of domains. It does not inspect
  content.

Do not use a box as the only barrier against code you do not trust.

## Reporting a problem

Use "Report a vulnerability" in the repository's Security tab on GitHub, which opens a private advisory.
Do not open a public issue until you have an answer. Include the steps to reproduce it.
