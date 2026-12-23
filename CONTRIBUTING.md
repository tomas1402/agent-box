# Contributing

1. `make test` must pass. It needs neither Docker nor network. If running `go test` by hand on macOS fails
   with `missing LC_UUID`, add `-ldflags=-linkmode=external` (the `Makefile` already does).
2. If you touch `boxd`, also run `make demo` (needs Docker).
3. A behavior change comes with its test. For `boxd` they live next to the code (`*_test.go`); for
   `boxctl`, in `tests/`.
4. `boxctl` has a versioned JSON contract (`docs/contract.md` and `docs/contrato.schema.json`).
   Adding fields or verbs does not break it; changing the meaning of an existing one does.
5. Commit messages in the present tense, saying what changes for whoever uses the tool.

Code, docs, commit messages, issues and PRs are in English. Existing identifiers and data fields in
Spanish are being migrated.

## Always agnostic

agent-box knows no specific deployment. Code, tests, docs, commits and PRs contain no names of
companies, clients, repos, machines, internal addresses or real ticket numbers: use `nodo-a`,
`mi-org/mi-repo` or work item `123`. Whatever is specific to you lives outside the repo, in
`/etc/agent-box/`, `~/.config/agent-box/` and your harness.
