<p align="center">
  <img src="docs/assets/logo.svg" width="96" alt="agent-box">
</p>

<h1 align="center">agent-box</h1>

<p align="center">
  One box per task for your coding agents, and a clock that does not let them say "done" without proof.
</p>

> **Status: alpha.** Its author uses it daily to open real PRs, but the interface still changes. Some data
> fields, identifiers and messages are still in Spanish, and [`docs/clock.md`](docs/clock.md) has not been
> translated yet.

[Get started](#get-started-in-5-minutes) ·
[First work item](#your-first-work-item) ·
[Urgent bugs](#an-urgent-bug) ·
[With an agent](#using-it-with-an-agent) ·
[Limits](#known-limits) ·
[Documentation](#documentation)

<a id="qué-problema-resuelve"></a>
## What problem it solves

If you run coding agents (Claude Code, Codex and the like) seriously, you run into three things:

- **The agent says it finished and it did not.** It ran the tests "more or less", skipped the failing one or
  opened the PR with broken lint.
- **Several agents at once take down the machine.** Each one launches its test suite and there is not enough
  RAM.
- **The agent has your credentials.** It can open the PR, comment on the ticket or push wherever it wants.

agent-box takes those three things away from the agent:

| | The agent, inside its box | `boxd`, outside |
|---|---|---|
| Edit code and run tests | yes | does not edit |
| Decide that the gates passed | no | yes: it runs them again itself |
| Open the PR and comment on the ticket | has no credentials | yes, and only with the gates green |
| Raise its own RAM | no | yes, if the node has free memory; otherwise the gate waits in a queue |

<a id="cómo-funciona"></a>
## How it works

```
 you / an orchestrator                      boxd (the clock, on the host)
        │                                            │
        │  boxd box create --wi 123                  │  creates box-123 (Docker), without credentials
        ▼                                            │
 ┌─ box-123 ────────────────┐   boxd publish         │  raises the box's RAM
 │ the agent edits and tests│ ◄───────────────────── │  runs the gates INSIDE: lint, tests, build, e2e
 │ its worktree, nothing    │                        │  requires e2e evidence from that run
 │ else                     │                        │  lowers the RAM
 └──────────────────────────┘                        ▼
                                  everything zero → opens the PR and comments on the ticket
                                  something red → "frenado" (blocked); after 3 failures, "escalado" (escalated)
```

- **The gates come from a file, not from the agent.** `boxd` copies the [harness](docs/harness.md) when it
  admits the work. The agent can change the repo, but not what is run to let it out.
- **The e2e has to leave evidence.** A Playwright or jest report written in that run. A skipped or flaky test
  does not count as green.
- **A program checks the rules.** Tests with every code change, review by someone else on the exact commit
  and, if you ask for it, one e2e per acceptance criterion that `boxd` has seen fail before passing. See
  [the rules](docs/harness.md#rules).
- **Each box says what it is on.** Code, tests, e2e, gates or PR: `boxd` deduces it from the files the branch
  touched.
- **You know how long each box worked.** `boxd times` separates box hours, wall-clock hours and parallelism;
  idle stretches do not add up.
- **What is not used gets freed.** An idle box is stopped and the worktree remains; on a node, the
  dependencies and build output of idle worktrees can be deleted on their own (`GC_APLICAR`). Your code is not
  touched.

<a id="palabras-que-usa-este-readme"></a>
### Words this README uses

| Word | What it is |
|---|---|
| Work item | The ticket (bug, story) being solved. Its number identifies the box: `box-123` |
| Worktree | The repo clone, specific to that task and on its working branch, mounted into the box |
| Gate | A command that has to exit zero for the change to go out: lint, tests, build, e2e |
| Harness | The JSON file with a repo's gates and rules |
| Clock | `boxd`: the program that runs the gates from outside the box and decides the outcome |
| Dry run | A `publish` that runs everything and writes nothing outside. It is the default mode |
| Node | A machine that runs boxes |

<a id="empezar-en-5-minutos"></a>
## Get started in 5 minutes

You need Docker running, Go 1.22 or newer, Python 3.9 or newer and `make`.

```bash
git clone https://github.com/tomas1402/agent-box.git
cd agent-box
make demo
```

`make demo` builds `boxd`, creates a real box, runs a gate inside and deletes it. It touches none of your
repos and no external service; it only writes to `bin/` and `~/.cache/agent-box-demo`. It takes a few seconds,
plus the image download the first time. You should see this:

```
1. Work item 9001 is admitted and its box is created (image debian:bookworm-slim).
   box created: True
   RAM ceiling while editing: 1200 MB
   variables with credentials inside the box: 0
2. publish runs the gates INSIDE the box, with the RAM raised for the run.
   the gate saw: host=7f99c3a69140 ceiling=5368709120
   RAM went up: True, and came back down: True
   result: ensayo_verde (dry run: the gates returned zero and nothing was written anywhere)
   what it would have run with --output execute: az repos pr create ...
   RAM ceiling after the run: 1200 MB
3. A box with a token in its environment does not publish: the clock checks it before running anything.
   result: credencial_en_la_caja, gates run: 0
4. The boxes are deleted.
```

`make ayuda` lists the rest: `demo-etapas` (the same idea without Docker), `panel`, `test`, `install`.

<a id="tu-primer-work-item"></a>
## Your first work item

You need:

- A clone of the repo for this task (`git clone`), on its working branch. A `git worktree` also works: box
  creation turns it into its own clone, so the main clone's `.git` is not mounted into the box.
- A Docker image with what your gates use. For a Node project, `node:22-bookworm`.
- Your tracker's CLI with a session: `gh` for GitHub, `az` for Azure DevOps.

**1. Write your repo's harness** and keep it outside the repo, so the agent cannot edit it:

```json
{
  "setup": ["npm ci"],
  "gates": [
    {"name": "lint",  "cmd": "npm run lint",  "hard": true},
    {"name": "test",  "cmd": "npm test",      "hard": true, "timeoutSec": 1200},
    {"name": "build", "cmd": "npm run build", "hard": true},
    {"name": "e2e",   "cmd": "mkdir -p e2e && PLAYWRIGHT_JSON_OUTPUT_FILE=e2e/report.json npx playwright test --reporter=json", "hard": true}
  ],
  "e2e": {"artifact": "e2e/report.json"},
  "prTarget": "main",
  "branchPrefix": "feature/",
  "reglas": {"testsConCodigo": true, "veredicto": true},
  "tracker": {"provider": "github", "repo": "mi-org/mi-repo"}
}
```

`reglas` (rules) turns on tests with code (`testsConCodigo`) and a review verdict (`veredicto`). All the keys
are in [`docs/harness.md`](docs/harness.md); there are full examples in [`examples/`](examples/).

**2. Install and set your fixed options.** `make install` copies `boxd` and `boxctl` to `~/.local/bin`.
Options go in `~/.config/agent-box/boxd.conf`, one per line:

```
docker=true
image=node:22-bookworm
runtime=runc
```

`runc` is Docker's common runtime. If your host has [gVisor](https://gvisor.dev), use `runsc`: it isolates
more. With gVisor on its own network add `dns=1.1.1.1,9.9.9.9`, because Docker's DNS does not answer there.

**3. Admit the work item and prepare its box.**

```bash
boxd --apply box create --wi 123 --worktree /path/to/clone --config harness.json --title "What the ticket asks"
boxd --apply prepare --wi 123      # runs the harness setup inside the box
```

Box creation first checks, with reads, that your git and tracker credentials work today.

**4. Work.** You or your agent edit the worktree. To see how a gate is doing without publishing:

```bash
boxd step --wi 123 --gate test
boxd status --wi 123
boxd list --observe --metrics
```

**5. Commit and ask for review.** With `reglas.veredicto`, someone who is not the author records it, and it
holds for that commit: `boxd verdict --wi 123 --approve --by "ana"`.

**6. Publish.** First the dry run, which runs all the gates and writes nothing outside:

```bash
boxd --apply publish --wi 123
```

```
  ok    lint                   exit 0        8 s
  ok    test                   exit 0      276 s
  ok    build                  exit 0       14 s
  ok    e2e                    exit 0       16 s

ensayo_verde: the gates returned zero. Nothing was written to the tracker. [...] With --output execute it publishes for real.
```

Then the real output, which runs the gates again, pushes the branch, opens the PR and comments on the work
item. It never merges:

```bash
boxd --apply --output execute publish --wi 123 --description pr.md
```

If a gate fails, `boxd` shows the end of its output and the work item is left `frenado`. After three failures
in a row on the same gate it is left `escalado` and `boxd unblock` is needed. When done,
`boxd --apply box remove --wi 123` deletes the box; the worktree remains.

`boxd help` lists all the verbs. Those that create, delete or publish do nothing without `--apply`: they show
what they would do. With `--json` any verb returns the full object.

<a id="sin-work-item-o-varias-cajas-para-el-mismo"></a>
### Without a work item, or several boxes for the same one

`--wi` is the box's name; the ticket comes from the number it starts with. `123-api` and `123-web` both hang
from 123. With a name without a number (`--wi fix-login`) there is no ticket: the PR goes out just the same and
the gate results stay in its description. `--ticket N` or `--ticket none` say it by hand.

<a id="un-bug-urgente"></a>
## An urgent bug

The full suite can take longer than the fix. The urgent lane runs a few gates before opening the PR **as a
draft**, and the rest with the PR already open:

```bash
boxd --apply box create --wi 123 --urgent --worktree DIR --config harness.json --title "..."
boxd --apply prepare --wi 123
boxd step --wi 123 --gate repro                            # the test that reproduces the bug: it must fail
# ... fix and commit ...
boxd --apply --output execute publish --wi 123 --urgent    # short gates, draft PR
# ... review by someone else ...
boxd --apply --output execute publish --wi 123             # all gates, takes it out of draft
```

The harness has to declare `urgente`. If the branch touches authentication, permissions, payments or migration
files, `boxd` refuses; it decides by path, so the review is still needed. Details and limits in
[`docs/clock.md`](docs/clock.md#carril-urgente).

<a id="usarlo-con-un-agente"></a>
## Using it with an agent

The repo ships a Claude Code plugin with the `usar-caja` (use a box) skill, which teaches the agent the whole
path and what to do with each `boxd` response:

```
/plugin marketplace add /path/to/agent-box
/plugin install agent-box@agent-box
```

After that it is enough to ask: "work on 123 in a box; the worktree is at X and the harness at Y".

<a id="el-tablero"></a>
## The board

`make panel` opens a board at `http://127.0.0.1:4319`: each repo's open PRs, one card per box in progress with
what it is doing and what is left, and for each ready box a verdict (`shipear`, `mirar`, `frena` or
`incompleta`: ship, look, stop or incomplete) with the evidence the tests left. The only thing it writes is
approving a PR, with two clicks of yours; it never merges. How it decides:
[`docs/clock.md`](docs/clock.md#panel).

<a id="varias-máquinas"></a>
## Several machines

`boxctl` operates one or more hosts ("nodes") over ssh: health, capacity, cleanup of disk and orphan
processes, an egress firewall with a list of allowed domains and a backup of uncommitted work before
restarting. It assumes a Linux node with systemd. To install one: [`docs/deployment.md`](docs/deployment.md).

<a id="límites-conocidos"></a>
## Known limits

- **It is not a certified security boundary.** With `runc` the isolation is Docker's. Read
  [`SECURITY.md`](SECURITY.md) before giving a box access to anything you care about.
- **The agent does not launch itself.** agent-box creates the box and controls the way out; how you put the
  agent inside (ssh, `docker exec`, your orchestrator) is up to you, as is giving it a scoped token.
- **Trackers: GitHub and Azure DevOps.** The GitHub one has tests of the commands it builds, but has not opened
  a real PR yet. The e2e report attachment in Azure has not been tested against a real Azure either.
- **Draft is not a lock in Azure.** Its documentation does not say that completing a draft PR is blocked: the
  firm stop is an approval policy on the target branch.
- **The board's verdict, `boxctl approve` and the deploy follower only work with Azure DevOps**, and the
  follower assumes Argo CD and an infra repo with `Update <x> image to <ref>:<build>` commits.
- **`boxd` sees that a test failed, not why.** That the initial red is for the right reason is for the reviewer
  to check.

<a id="documentación"></a>
## Documentation

| Document | What for |
|---|---|
| [`docs/harness.md`](docs/harness.md) | Writing the harness: keys, rules, e2e plan, trackers, old debt |
| [`docs/clock.md`](docs/clock.md) | How `boxd` decides: verbs, states, urgent lane, memory, board (still in Spanish) |
| [`docs/deployment.md`](docs/deployment.md) | Installing or updating a Linux node |
| [`docs/contract.md`](docs/contract.md) | The JSON of `boxctl` and of the `boxd` heartbeat, to integrate them |
| [`docs/e2e-library.md`](docs/e2e-library.md) | The e2e journey catalog (design, partly not implemented) |

| Folder | What is there |
|---|---|
| `boxd/` | The clock (Go): boxes, gates, state, publishing |
| `boxctl/`, `panel/` | CLI to operate nodes and serve the board (Python and HTML, no dependencies) |
| `caja/`, `image/` | What runs inside a box, and an example Dockerfile |
| `host/`, `config/`, `install.sh` | What runs on a node: firewall, timers, configuration and installer |
| `plugin/`, `examples/` | Claude Code plugin and example harnesses |
| `ops/`, `tests/` | Demos and tests of `boxctl` and the scripts; those of `boxd` live next to the code |

<a id="contribuir"></a>
## Contributing

`make test` runs everything that needs neither Docker nor network. The rest is in
[`CONTRIBUTING.md`](CONTRIBUTING.md).

<a id="licencia"></a>
## License

[MIT](LICENSE).
