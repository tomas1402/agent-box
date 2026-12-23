# The clock: one box per work item

Current design of `boxd`, the clock daemon. A work item (WI) goes into a box and comes out as a PR only
if a process that is not the agent re-runs the gates and all of them return zero. The agent edits and
tests. It does not update the WI, does not open the PR and does not raise its own RAM.

The mechanism is that of any lock: a long instruction file does not get followed; a program that runs the
check and refuses the way out does.

You can see it working, without Azure and with local docker, with `ops/demo-caja.sh` (create, publish,
remove) and `ops/demo-etapas.sh` (how a box's stage is deduced).

Phases, stages, error codes, state fields and harness keys keep their original Spanish names, explained
here the first time they appear.

## Parts

1. **boxd**: one binary per node. Owner of the boxes, the RAM and the write credentials (tracker and
   permission to open PRs). Lives in `boxd/`.
2. **The state**: one JSON file per WI on the host (`--state-dir`, or `AGENT_BOX_ESTADO`, or
   `~/.local/share/agent-box/wi`; on a node, `/var/lib/agent-box/wi`). Only boxd writes it. Each WI has a
   lock (`<id>.lock`, flock): two `publish`, or a `heartbeat` in the middle of a `publish`, do not overwrite
   each other's state.
3. **The panel** (`boxctl panel`): reads that state and shows it. If the panel is down, the clock still
   blocks the way out.

The tool that opens the agents' sessions is not replaced: it opens the terminal inside the box and knows
nothing about the gates.

## Verbs

| Verb | What it does |
|---|---|
| `box create --wi ID --worktree DIR --config harness.json [--title T] [--ticket N\|none] [--urgent]` | Admits the WI (see "With and without a work item" and "Urgent lane"): reads `harness.config.json` once and stores in the state the gates, the setup, the rules, the e2e artifact and the PR target. With `--docker --apply` it creates the box `box-<id>` (label `agent-box.wi`, no `--env-file`). The box works on its own clone (`git clone`). If the directory is a `git worktree`, creation turns it into its own clone right there (`convertido: true`); if it cannot, it leaves it as it was and answers `worktree_enlazado` with the reason. It records the outgoing branch and the remote URL, which comes from the harness (see "Own clone and delivery"). Operator options: `--remote URL`, `--base-commit SHA` (the commit `testsConCodigo` is measured against; by default HEAD at creation) and `--clone PATH/.git` (old-model boxes only). |
| `box remove --wi ID` | Deletes the box. The worktree stays on the host. |
| `prepare --wi ID` | Runs the harness `setup` inside the box (`npm ci`, etc.). |
| `step --wi ID --gate NAME` | Runs one gate to check progress. Does not publish, and leaves the log for the panel. |
| `publish --wi ID [--urgent] [--description FILE]` | The only way out (see below). With `--urgent`, the short gates and a draft PR. |
| `status --wi ID` | The stored state of a WI. |
| `list [--observe] [--metrics] [--idle-days N]` | All boxes: phase, stage, RAM and CPU. It is what the panel reads. Marks with `quietaDias` (idle days) the unfinished ones with no activity for N days or more (7; 0 marks none). Informational only: deletes and stops nothing. |
| `harness --wi ID --config FILE` | Takes a harness change to a live box without removing and creating it (see "Harness on a live box"). Without `--apply` it shows the difference. |
| `heartbeat [--wi ID]` | Recomputes the stage by looking at the branch's files. |
| `unblock --wi ID` | Re-enables `publish` after an `escalado` (escalated). |
| `reopen --wi ID` | Takes a WI out of `listo` (ready). |
| `comment --wi ID --report JSON` | Posts a `publish`'s comment again. |
| `refine --wi ID --acceptance FILE` | Stores the story's criteria (and any load thresholds) as the host passes them. Invalidates an already validated plan. |
| `plan validate --wi ID` | Validates `.caja/e2e-plan.json` against those criteria and stores the copy that counts, with its hash. Lists all problems together. |
| `plan verdict --wi ID --approve\|--reject --by NAME [--note T]` | The automated review of the plan against the criteria. Holds for that hash. |
| `close --wi ID` | Moves to `cerrado` (closed) a WI (also a `listo` one) whose PR was merged: confirms it in the tracker and records the merged commit. With `--docker --apply` it burns the box right away. |
| `burn (--wi ID \| --closed)` | Deletes everything of a closed box on the node (see "Burn"). Without `--apply` it lists what it would delete. |
| `cool [--wi ID]` | Stops boxes without real activity (see "Cooling"). Run by the `agent-box-enfriar` timer. |
| `times` | Box hours, wall-clock hours and parallelism (see "Times"). Read-only: always runs. |
| `resume --wi ID` | Starts a cold box. `step`, `prepare` and `publish` do it on their own. |
| `migrate --wi ID` | Moves a box from the old model to its own clone (see "Own clone and delivery"). Without `--docker --apply` it says what it would do. |
| `forget --wi ID` | Removes the WI from the state (to `olvidados/`, the forgotten folder) and burns the box; refuses if there is unpublished work. |

Verbs that create, delete or publish (`box create`, `box remove`, `prepare`, `publish`) do nothing without
`--apply`: they show what they would do. `step` and the read verbs always run.

## States (phase)

| Phase | Who sets it | What is true |
|---|---|---|
| `admitido` (admitted) | `box create` | There is a box and a worktree. No file has been touched yet. |
| `trabajando` (working) | the first file touched (`heartbeat` sees it) | It is being edited. Says nothing about the gates. |
| `listo` (ready) | `publish` with all hard gates at zero | Hard gates green in a boxd run, fresh e2e evidence, comment written on the WI and PR open. |
| `frenado` (blocked) | `publish` with some gate or check red | What failed is recorded (`ultimoGate`, last gate) with the tail of the log. The agent keeps editing. |
| `escalado` (escalated) | 3 `publish` in a row failing on the same gate | `publish` refuses until a person runs `unblock`. The box is not deleted. |

There is no state "the agent says it already tested". A `step` by the agent runs a gate and leaves the log;
`publish` ignores it and runs everything again.

## Stage

Besides the phase, each box shows what it is on (`heartbeat` and `list --observe`): `sin-cambios` (no
changes), `codigo` (code), `tests`, `e2e`, `docs`, `gates`, `publicando` (publishing) or `inactiva`
(inactive: 10 minutes without touching a file). The stage comes from the branch's files and from the gate
being run; the agent does not declare it. The state also stores how many files of each class the branch
touched, and the latest events.

## With and without a work item

`--wi` is the box's id, not the work item's. The PR, the comment and the attachment hang from the
**ticket**, which comes from:

1. `--ticket N` at creation, if given;
2. otherwise, the number the id starts with: `123`, `123-api` and `123b` hang from 123, so one WI can
   have a box per repo;
3. if the id does not start with a number (`fix-login`), or with `--ticket none`, there is no ticket.

Without a ticket the PR goes out just the same, unlinked; nothing is commented or attached, and the gate
results stay in the PR description. It is a good idea to pass `--title`: it is the PR title.

## Urgent lane

For a bug that cannot wait for the full suite. It removes no controls: it runs some before the PR and the
rest with the PR already open, as a **draft**. GitHub does not let you merge a draft. In Azure DevOps a
draft disables votes and does not run validations, but its documentation does not say completing it is
blocked: there the firm stop is an approval policy on the target branch.

| | Before the draft (`publish --urgent`) | Before taking it out of draft (`publish`) |
|---|---|---|
| Gates | `urgente.gates` and `urgente.repro` | All hard ones and fresh e2e |
| Test that reproduces the bug | boxd must have seen it fail | Same |
| Review by someone else | No | Yes, of the commit going out |
| E2e plan and report per criterion | Not required | Not required |

The harness declares it; without this section, `box create --urgent` is refused (`urgente_config`):

```json
"urgente": {
  "gates": ["lint", "type-check"],
  "repro": {"name": "repro", "cmd": "<runs only the tests the branch touches>"},
  "excluir": ["billing"]
}
```

Order: `box create --urgent`, `prepare`, write the test, `step --gate repro` (must come out red), fix,
`publish --urgent`, review, `publish`.

- **Red.** It counts if the command ended with exit 1 to 123 and the branch already touches a test. It does
  not tell a failing test from one that does not compile. `repro` must not return 1 when there are no tests
  to run: have it exit 125.
- **Excluded areas** (`urgente_excluido`). By the path of what the branch touches: authentication, login,
  guards, tenant, permissions, encryption, secrets, payments, collections, migrations, schemas and SQL,
  plus `urgente.excluir`. It errs on the side of too much. What the path does not say (an unfiltered query
  in a shared service) it does not see: that is what the review before leaving draft is for.
- If the branch's PR is no longer a draft, `publish --urgent` refuses (`pr_abierto`): it would push commits
  without the suite into something that can be merged.
- `borrador_abierto` (draft open) is not `listo`: the box stays `trabajando` until the full `publish`.

## The only way out: `publish`

`boxd publish --wi <id>` runs on the host, not in the agent's session:

1. It stops right away if the WI is `escalado`, is already `listo`, another `publish` holds the lock
   (`en_curso`, in progress), the probe sees credentials or forbidden mounts in the box
   (`credencial_en_la_caja`, `caja_sucia`; in an own-clone box, also any mounted `.git` that is not its
   worktree's) or the burst does not fit in the node's budget (`presupuesto`). With `--output execute` and
   without `--docker` it refuses (`sin_docker`): the gates that enable a way out run in the box. The dry
   run does run without `--docker`.
   Then it computes the outgoing branch (the one recorded at creation or `branchPrefix`+ID; never the one
   at the worktree's HEAD) and refuses if it is `main`, `master`, `qa`, `develop`, `dev` or `prTarget`
   (`rama_protegida`), or if it is not a branch name (`rama_invalida`). And it **pins the commit**: it
   imports the box's HEAD into boxd's repo (`entrega` if it cannot). That commit is the verdict's (its SHA
   and author are read from boxd's repo), the one compared again at the end and the only one pushed. If the
   worktree has versioned files modified and not committed, it refuses (`arbol_sucio`): gates run on the
   files and would certify something that does not go out. Untracked files do not count (gates leave
   reports): until the check runs in a new container from the commit, an untracked file can still influence a
   gate or satisfy `testsConCodigo`.
2. It raises that box's RAM ceiling to the burst, runs the gates and lowers it when done, even if they fail.
3. It runs each `hard: true` gate of `harness.config.json`, inside the box with `--docker`. Each gate has a
   time limit (`timeoutSec`; without it, 30 minutes). When it expires, the gate's process group inside the
   box is killed, its end is confirmed and the gate counts as failed (exit 124, no retry; see "Expired time
   limit"). A failure that already existed on the base (`baseline`, marked `preexisting`) does not block,
   unless it is the node's fault: memory, time limit, dead box, gate that never ran or missing test report
   always block, even if the base has that gate red with the same exit.
4. Before running any gate it has already applied the harness rules (`reglas`), which spend no RAM and do
   not count as failures: `testsConCodigo` (a commit that changes code must bring tests or e2e; otherwise
   `sin_tests`. An old box without the creation commit in its state does not adopt the current HEAD when
   creation is repeated: the rule gives `reglas_git` until the operator passes `--base-commit`. It is
   measured on the diff of the pinned commit against the creation commit, which is in the state: an
   uncommitted test in the worktree does not reach the PR and does not count. Known limit: if the branch
   brought commits from `prTarget` newer than the creation, their files are counted) and `veredicto`
   (someone who is not the author approved exactly this commit; otherwise `sin_veredicto`,
   `veredicto_rechazado` or `veredicto_viejo`). The review is recorded from the host with
   `boxd verdict --wi ID --approve|--reject --by NAME`. The rules fail closed: if evaluating them needs git
   and git does not answer (the branch's files cannot be listed, the creation commit does not exist, the
   commit or its author cannot be read), `publish` refuses with `reglas_git`. A rule is never skipped.
5. It requires e2e evidence at the path `e2e.artifact` declares: it must exist, be inside the worktree and
   have been rewritten during this run. If it is a known report, it must be green:
   - Playwright JSON report: at least one expected test, and none failed, flaky or skipped. A skipped test
     is not green.
   - jest JSON report: at least one passed test, and none failed, pending, `todo` or failed suite.
   - own journey file: `ok` true and every step `ok`.
   A paragraph in the chat does not count.
6. Only if everything returns zero, in this order:
   0. Compare again: it reads the box's HEAD once more. If it is no longer the pinned commit (someone
      committed while the gates ran), nothing goes out: `sha_cambio`. It does not count as a failure.
   1. `git push` of the pinned commit to the outgoing branch (`<sha>:refs/heads/<branch>`), fast-forward
      only (never force). It goes out **from boxd's repo** to the URL recorded at creation: no git runs in
      the worktree, its config is not read, and no write permission on the worktree is needed. It runs as
      whoever invoked `sudo boxd` (`SUDO_USER`: the person, or their agent with their session), otherwise as
      the worktree owner, or as `--push-as USER` (`current` = whoever runs boxd): that user must have the git
      credential for the remote. Without an imported commit or without a URL it does not push (`sin_commit`,
      `sin_remoto`).
   2. It looks for the branch's PRs towards `prTarget`. An open one is reused (no other is opened) only if
      the tracker shows it at the pinned commit; if it shows another, or does not say which, it stops with
      `pr_otro_commit` (someone pushed to the branch outside the clock, or the tracker has not refreshed
      yet: run `publish` again). One already merged with the same commit leaves the WI `listo` without
      opening anything. If there is none, it opens the PR and queries it again by the number its creation
      returned (another open PR of the branch does not count): if the tracker does not show it at the pinned
      commit, also `pr_otro_commit` and the WI does not become `listo`. The e2e report is attached from
      boxd's copy of the already validated bytes, not by reopening the worktree path.
   3. Only with the PR in place, the comment on the WI. The commented commit is stored (`comentado`): a
      retry on the same commit does not comment again.
   If a step fails, the WI is left `frenado` with `push`, `pr`, `pr_otro_commit` or `wi`, and the reason
   (the CLI's stderr, without URLs with credentials or tokens) appears in the response and in the events. It
   never merges or deploys. The comment includes only the gate output lines that start with known prefixes
   (`jest: `, `lint: `, `already broken in `, `flaky `); the rest of the tail is never copied, because a
   secret may show up there.
7. It leaves the WI `listo`, or `frenado`/`escalado` with the gate that failed.

### Own clone and delivery

Each box works on **its own clone** of the repo (`git clone URL DIR`), not on a `git worktree`: the box
mounts only that directory, with its `.git` inside. The workspace clone's `.git` never enters a new box, so
the agent cannot plant hooks or config in a repo that another person or another box later uses.

If whoever creates the box set up the directory with `git worktree add`, `box create --apply` converts it
in place, after the preflight: it keeps the commit, the branch, what is staged and what is uncommitted, and
checks that `git status` gives the same before and after. The new clone brings the current branch and the
target branch; the other branches stay in the clone it hung from. A script (`clonpropio.sh`) runs it in
`--clone-container` as `--user`, or on the host as the directory owner, never as root. It refuses with a
merge or rebase in progress, with conflicts in the index or with sparse checkout. Boxes created with the
old model are not touched: they go through `migrate`.

Work leaves the box as data, not as a repo. The clone's objects are never read in place (nor as an alternate
of another repo: git would follow their `alternates` and their links). They always arrive as a `git bundle`,
which boxd's git verifies (`git bundle verify`) before importing it into a repo of its own,
`<state-dir>/repos/<id>.git`, which is never mounted into any box:

- with `--docker`, the box builds the bundle (`docker exec ... git bundle create - HEAD`). If the box is off,
  `step`, `publish` and `verdict` start it; `heartbeat`, `list --observe`, `cool` and `burn` do not: for them
  an off box with a commit boxd does not have yet is "no data" (the last thing seen stays).
- without `--docker` there is no box (the dry run on a person's machine, the tests): boxd copies the files in
  `objects/` to a mirror of its own, confined and without following links, and builds the bundle there. A
  clone that declares `objects/info/alternates` is rejected (`alternates`).

The commit never comes from text the box printed: it comes from what ended up in boxd's repo.

**The host never runs git on the agent's clone.** That clone's config can execute anything in whoever runs
git there (`filter.*.clean`, `diff.external`, textconv, `core.fsmonitor`, hooks, `core.sshCommand`,
`gpg.program`) and no list of options turns all of it off. From the clone, boxd only reads `HEAD`, the refs,
the index and `info/exclude`, as files. All the work is done in its own repo (`gitobs.go`): the diff and the
author come from there; uncommitted changes come from an index of boxd's own with the worktree as working
directory (`diff-files` and `ls-files`), without filters. Two consequences: a file under a filter (LFS)
always shows as modified, because boxd does not run the filter (and so `publish` gives `arbol_sucio`); and a
repo with reftable can only be read with the box on.

**Every box file is opened confined** (`confinado.go`): each segment of the path is opened with `openat`
and `O_NOFOLLOW` from the worktree's (or clone's) descriptor, so a symbolic link anywhere on the path is an
error and not a read or write on the host. This applies to the e2e and load reports, the evidence, the plan,
`.caja/informe.html`, `info/exclude`, `HEAD`, the refs and the index. What boxd writes goes to an exclusive
temporary file with a random name and is renamed. A link is neither evidence nor a report (`e2e_ausente`).

**The operator decides which remote is published to, never the clone.** The URL comes from the harness
(`tracker.remote`, or `tracker.orgUrl` + `tracker.project` + `tracker.repo` in Azure;
`https://github.com/<tracker.repo>.git` in GitHub) or from `box create --remote URL`, stays in the state
(`remoto`) and is valid only if it is `https`, to the declared provider's server (`dev.azure.com`,
`*.visualstudio.com`, `github.com` or that of `orgUrl`) and to the same organization, project and repo as
the harness (the same repo name in another organization is not valid). A URL left in the state is only used
if the operator recorded it with `--remote` (`remotoOrigen: operador`); any other is derived again from the
tracker. Otherwise, `remoto_no_permitido`; if the harness is not enough to build it, `sin_remoto` (the
preflight says so at creation). The clone's `origin` is not read: the agent can rewrite it. The git that
carries the credential of whoever runs boxd (the push and the `ls-remote`) goes to that URL, after `--`, from
boxd's repo or from `/`. The outgoing branch also stays in the state (`rama`: the clone's at first creation
if it works, otherwise `branchPrefix`+ID; it is not read from HEAD again afterwards).

`boxctl` follows the same rule: its git over the workspace repos (`clean`, `prune`, `salvage`, `gc`,
`maintenance`) runs inside the box (`docker exec -u agent`); with the box off it returns `sinDatos` (no data)
and runs nothing on the host.

**Old model.** A box created before this change (a `git worktree` with the clone's `.git` mounted writable)
keeps working: its state has no `modelo` and boxd reads it as `viejo` (old); `list` and `status` say so. It
also delivers by bundle and also pushes the pinned commit. Which clone that worktree hangs from comes from
boxd's inventory, not from the worktree's `.git` file (which the agent writes): the state's `clon`
(`box create --clone PATH/.git`) or the node's `<WORKSPACE>/<tracker.repo>/.git`, and it is verified that the
clone recognizes the worktree as its own. Without that, `clon_no_confiable` (untrusted clone): nothing from
there is mounted or read. Repeating `box create` does not migrate it (nor change its creation commit or
branch). To move it to its own clone: `boxd --docker --apply migrate --wi ID`, which

1. asks the box for the commit and the index (as a commit, so that what is only staged travels too) and stops
   it. With the box stopped it rereads `HEAD`, the branch and the index: if they are not the bundle's
   (someone committed in between) it starts it again and repeats, up to three times (`migrar_en_movimiento`).
   What was read with the box stopped is what gets converted;
2. builds the new `.git` in boxd's state with the objects that arrived by bundle, verifies it is complete and
   copies it to the worktree, confined. What was staged, modified or untracked stays the same; the new
   clone's `origin` is the harness's. The original clone is not touched (it keeps the worktree entry until a
   `git worktree prune`); the stash and the other local branches are still there;
3. renames the old box to `box-<id>-previa` and creates the new one, without the clone's `.git` (what was
   installed inside is lost: `prepare` has to be run);
4. reads the new box's real mounts and only if none exposes a `.git` outside the worktree moves the state to
   `clon` and deletes the old box.

If any step fails, it undoes everything: deletes the new box, gives the old one its name back and starts it
if it was running, removes the new `.git` and restores the original `.git` file. The state does not change
(`deshecho: true`, undone, in the response). If the rollback also fails, it is not reported as undone: the
error is `migracion_rota` (broken migration), the detail of what did not come back stays in the state
(`migracionRota`) and `publish` and `migrate` refuse until a person fixes it by hand and runs
`boxd migrate --wi ID --resolved`. The state (history, plan, verdict, creation commit, branch, PR, events) is
not rebuilt: only `modelo` and `remoto` change.

### Dry run and real output

By default (`--output record`) `publish` is a **dry run**: it runs everything and builds the `az` commands,
but only records them in the result; it writes nothing to the tracker and does not open the PR, and a green
dry run (`ensayo_verde`) does not leave the WI `listo`. If it was `frenado`, it goes back to `trabajando` and
the failure counter is reset to zero. An `informe_sin_evidencia` does not add to that counter. With
`--output execute` it runs the provider's CLI using the credentials in `--supervisor-env` (by default
`/etc/agent-box/supervisor.env`). The provider comes from `tracker.provider` in the harness: `azure` (`az`
CLI), `github` (`gh` CLI, with `tracker.repo` as `owner/repo` and the work item as an issue) or `ninguno`
(none: the gates decide and nothing is written outside). Adding another one means implementing the
`Proveedor` interface in `boxd/internal/reloj/proveedor.go`. Without `--apply`, `publish` only lists the hard
gates it would run (`seco`, dry).

The e2e report attachment through `az rest` has not been tested against a real Azure yet: try it first with a
test WI.

### E2e journeys in `publish`

If the WI has pinned journeys (`viajes`) or proposals in `e2e/propuestas/<id>.json`, `publish` runs them
along with the gates, with evidence: an `npx playwright ...` journey leaves its JSON report as the artifact.
A proposal only counts if its command starts with an allowed runner, ran in this pass and its artifact is
fresh and green. A failing pinned journey is only forgiven if a green proposal replaces it and covers the
same criteria. Note: today the CLI does not pin journeys (`box create` does not read the catalog); details in
[e2e-library.md](e2e-library.md).

## E2e evidence per acceptance criterion

All of this is turned on with `reglas.planE2E: true` in the harness. Off (the default), existing harnesses
and flows do not change; the only things that always run are the attachment and the comment table (the table
only appears if there is a plan).

Phases of a WI with the rule on: create -> `prepare` -> **refine** -> e2e red -> implement -> `publish`.

1. **Refine.** The host passes the criteria with `boxd refine` (the plan does not declare its own: it would
   certify itself). The box writes `.caja/e2e-plan.json`: one journey per AC, titled `AC<n>: <text>`, with
   `clase` (`funcional`, `compuesta`, `carga`: functional, composite, load), `stack`, `datos` (fixtures,
   volume, tenants), `umbrales` (load thresholds) and `costo` (cost); plus an optional `effort` with the
   correction it proposes (boxd does not write it to the board). `boxd plan validate` checks without judging:
   each AC has its journey and none for another criterion, none empty or duplicated (one journey per AC), all
   with stack and data, composite ones with at least two services, a local stack and, if the harness declares
   `stack.servicios`, only those. A reviewer agent (another one, as with `verdict`) critiques the plan against
   the ACs and records it with `boxd plan verdict`. There is no human approval.
2. **Lock.** Without a validated and approved plan, `step` and `publish` stop (`plan_sin_validar`,
   `plan_sin_veredicto`, `plan_rechazado`). The approval holds for the file's hash: if it changes afterwards,
   `plan_cambiado`.
3. **Red before green.** `step` reads the e2e report (the one in `e2e.artifact`, if rewritten in that step)
   and records per AC, in the host state, whether any test failed or passed. `publish` refuses
   (`sin_rojo_inicial`) if any AC never failed in a boxd step, and (`ac_sin_verde`) if the final report has
   no green for a functional or composite journey. A test's AC comes from its title (`AC<n>:`); jest and
   Playwright reports are read. Limit: boxd sees that a test failed, not that it failed for the right reason;
   the reviewer looks at that.
4. **Load and stack, always local.** The harness can declare
   `"stack": {"compose": "...", "servicios": [...], "destinos": [...]}` and
   `"carga": {"reporte": ".caja/carga.json", "defaults": {...}}`. boxd rejects at creation a stack, a
   destination or a `carga`/`stack`/`e2e*` gate that hits anything non-local (localhost, loopback,
   `host.docker.internal` or a compose service without a dot): never QA or a shared environment, with
   fixtures or generated data. boxd does **not** bring up docker or run k6: the harness gate does; boxd
   validates the summary report. Own format: `{"p95Ms", "errorPct", "throughput", "tenants", "registros"}`;
   it also accepts k6's `--summary-export` with `tenants` and `registros` added at the root (the k6 shape is
   taken from the documentation, not tested against a real run). `publish` requires a fresh report that meets
   the plan's thresholds and volume (`carga_umbral`, `carga_sin_reporte`, `carga_vieja`, `carga_formato`,
   `carga_sin_gate`).
5. **Load thresholds.** From lowest to highest priority: boxd's default (p95 < 1000 ms, 0% errors, 3 tenants
   x 100,000 records), the harness `carga.defaults` (per repo) and `carga` in the `boxd refine` file (per
   story). Load journeys inherit what they do not declare.
6. **Attachment and table in `publish`.** After opening or reusing the PR and before the comment, it uploads
   the e2e report to the work item over REST (`POST _apis/wit/attachments?fileName=...` and `PATCH` of the
   work item with an `AttachedFile` relation), with `az rest`: the same credentials as `--supervisor-env`. It
   requires `tracker.orgUrl`; without it, or with GitHub, it is skipped. The attached commit is stored
   (`adjuntado`) so a retry does not upload twice; if it fails, the WI is left `frenado` with `adjunto`
   (attachment) and nothing is commented. The comment adds the table `AC | Journey | Initial red | Final
   green` and carries the phrases `Clock ...: gates green` and `E2E: N passed, none skipped`, which outside
   tools search for in the comment.

Not done: marking the ACs `[x]` in the `AcceptanceCriteria` field, moving the WI to Closed, the
`Plan de e2e` (e2e plan) comment, and the per-AC status and per-phase tokens in the panel.

## Who can do what

| Action | Agent, inside the box | boxd, on the host |
|---|---|---|
| Edit the worktree | yes | no |
| Run tests | yes | yes, and only boxd's run counts to get out |
| `git push` of the branch | yes, with a contents-only token | yes: pushes the pinned commit from its repo, to the branch it computes |
| Open the PR | no PR permission | yes |
| Write in the tracker | no token | yes |
| Raise `memory.max` | no | yes, within the node's budget |

Write credentials live in `supervisor.env` (mode 600, root), outside the box. boxd rejects a box that mounts
`docker.sock` or `supervisor.env`, or that carries a token in its environment (`GH_TOKEN`, `GITHUB_TOKEN`,
`AZURE_DEVOPS_EXT_PAT`, `AZURE_DEVOPS_PAT`, among others): in that case `publish` runs no gate. That the box
image has no logged-in `gh` and no sudo is a design condition met by whoever builds the image; boxd does not
check it. Without that cut the clock would be a signboard.

## Memory for other programs: `reserve`

`boxd reserve --id ID --mem-mb N --status-file PATH -- CMD` runs CMD on the host while N MB of the node's budget
count as taken, so gates and other programs share the node. It never waits and never passes a queued gate.

PATH says whether CMD ran: `{"admitted":true}`, or `{"admitted":false,"code":"...","reason":"..."}`. Read it instead
of the exit code, because CMD can use the same numbers. If CMD did not run, boxd exits with 75 (`no_room`: try
later), 69 (`never_fits`: more than the node has), 70 (`error`) or 2 (wrong arguments). Otherwise it exits with
CMD's own code, or 128 plus the signal that stopped it.

boxd passes INT, TERM, HUP and QUIT on to CMD. On Linux, CMD also gets TERM if boxd is killed.

## CPU and processes

Each box is born with `--cpus` (the cores docker sees minus two; `--box-cpus`) and `--pids-limit` (4096;
`--box-pids`). A box created before those limits existed gets them at its next gate; if docker cannot set
them, boxd warns on stderr and the gate runs anyway. Limits a box already has are not overwritten. The limit
is per box: several at once can add up to more than the node. There is no disk quota.

## RAM: admission by real memory

Until November 2026 boxd granted the burst by adding up the ceilings (`memory.max`) of the live boxes against
a fixed budget (`presupuesto-mb=12288`, today `budget-mb`). With seven idle boxes reserving 1.2 GB each but
using 100 MB, a 5 GB gate was rejected or died by OOM with half the node free. Now, with `--docker`:

1. **How much each gate asks for.** The larger of the gate's `memMb` in the harness and what has been learned
   about that gate in that repo (`<state>/aprendido/picos.json`, learned peaks); if there is neither,
   `--burst-mb`. Never less than the editing ceiling nor more than the node's cap (`--budget-mb`, and always
   at most total memory minus the margin). What is learned is four separate values per gate: `picoMb` (the
   largest peak of a green run; does not go down on its own), `ultimoMb` (the last green one), `techoMb` (the
   ceiling it last passed with) and `oomMb` (the largest ceiling it died with from memory). The learned
   request is `picoMb` plus 30%, not exceeding `techoMb` (if it already passed with that, no more is needed,
   and a peak inflated by file cache does not make the request grow run after run). If it ever died from
   memory: `techoMb` when it passed with more than that, or twice `oomMb` while it has not passed. That way a
   low learned peak corrects itself. What is learned never asks for more than the node could give with none
   of its gates running (what the harness declares, and the retry with double, are not touched). A harness that names no
   repo or remote learns under a key made of its title prefix and hard gates, so one project does not move
   another's numbers; changing the command of a hard gate starts that key over. The old format (one number per gate) is still read. To make a gate ask
   for less again, delete its entry from the file.
2. **When it gets in.** If the host's `MemAvailable` (`/proc/meminfo`) minus `--margin-mb` (1 GB) minus what
   the already running gates asked for and do not use yet (request - `memory.current` of their box) is enough,
   and fewer than `--parallel-gates` are running (default: half the cores).
3. **If it does not fit, it waits.** A FIFO queue per node in `<state>/capacidad/cola/`. A gate of
   `--heavy-mb` (3 GB) or more always goes through the queue: two big suites do not start together unless
   memory is enough for both. A light one only slips in if it leaves room for the first in the queue. boxd
   reports `queued, position N` (with the reason) on stderr and the heartbeat shows it in `cola`. After
   `--queue-max-min` (60) the gate turns red with cause `memoria` and a diagnosis. A boxd that dies while
   waiting leaves no ticket: it is cleaned up by pid. The first in the queue that asks for more than what is
   free for 10 minutes with no gate running is never going to: it leaves with `no_entra`, cause `memoria`, and the ones
   behind it get their turn.
4. **The box is raised to what was asked** with `docker update` before the gate and goes back to the editing
   ceiling when done. boxd confirms with `docker inspect` (`HostConfig.Memory`) that the ceiling stuck. If
   the ceiling did not end up as asked, going up or down, the gate **does not run**: it turns red with cause
   `memoria` and docker's error in the diagnosis (before, it ran with 1.2 GB and died without saying why, or
   with more memory than it had reserved on the node). `step` returns the box to the editing ceiling while
   holding the WI's lock: a second `step` that gets `en_curso` does not touch the running gate's memory.
5. **The peak** comes from `memory.peak` of the box's cgroup v2, which is the maximum since the container
   started and not the gate's: the raw value is never used. If the kernel allows resetting it (Linux 6.12, by
   writing to the file) it is reset before the gate; otherwise it only counts when it rose during the gate. In
   any other case the sampling of `memory.current` every 2 s without the inactive cache counts. A peak stuck
   to the ceiling is kept: how much of it was reclaimable cache cannot be measured, and what stops the request
   from growing is the `techoMb` cap, not discarding the measurement.
6. **Whether the box died** is known from `docker inspect` (`State.Status`, `State.OOMKilled`,
   `State.ExitCode`), before and after each gate. Under gVisor OOM kills the whole container and its cgroup
   disappears, so `oom_kill` in `memory.events` does not see it (it still holds with runc, where the container
   survives). Also, on any red gate, whatever its exit and output, boxd reads the container's `oom`, `die`
   and `kill` events (`docker events --since --until`, which answers and exits) and repeats events and inspect in a loop
   until it finds an `oom`, a `die` or a container that is not running, or until 5 s are used up: docker may
   publish the event after the gate has returned. A `die` is a dead box even if inspect does not get to show
   it, and an `oom` or a `die` with exit 137 is a memory cause, unless docker got a `kill` for the container
   and nothing else says OOM: then someone stopped or removed the box (cause `detenida`), nothing is learned
   and neither that gate nor the ones left in the run restart it. The same goes for a box taken down while the
   gate was in the queue. Only events strictly later (`timeNano`) than
   the start of that attempt count: the first attempt's OOM is not attributed to the retry. The cost: every
   red gate takes up to 5 s longer to return. A dead box is always restarted, with its DNS, retry or not: the
   following gates do not find "container is not running". What the setup or the agent left running inside
   does not come back on its own; boxd says so in the diagnosis. It stays in the WI's events
   (`caja: rearrancada` or `no_arranca`: box restarted, or did not start).

**Stopping boxd.** `step`, `prepare` and `publish` answer the first Ctrl-C, `kill` or closed session by killing
the gate's process group in the box and lowering its ceiling before leaving; a second one ends boxd right away.
With `kill -9` boxd cannot do it: the next gate of that box, or `boxd cool --apply` (every 5 minutes on a node),
stops what was left running (event `gate: left_running`). It only touches gates boxd started, and only with the
work item's lock free.

`budget-mb` at 0 (the default) is physical RAM minus the margin; a fixed value still works as an override and
is only used to validate the profile and as the total on a machine without `/proc/meminfo` (the Mac). Without
`--docker` (the Mac, the tests) the old count by reservations still applies.

The node snapshot appears in `boxd heartbeat --json` (`datos.capacidad`) and in `list --metrics`
(`nodo.capacidad`). If a box is waiting on one node and another node in the fleet has more than 1 GB more
free, the `boxctl` panel says so. boxd does not move a box between nodes (the worktree, the image and the
agent's session live on its own): new work is sent with `worker create --node X`.

## Readable failure and retry

A red gate leaves `fallo` (failure) in the WI's state: the last 60 lines of its output without credentials,
exit, duration, memory peak, cause and a one-line diagnosis.

| Cause | How it is recognized | What boxd does |
|---|---|---|
| `memoria` (memory) | docker says the container died with `OOMKilled` or exit 137, the cgroup's `oom_kill` went up, the gate exited 137, or the output has a runtime or kernel line (node heap, `runtime: out of memory`, `OutOfMemoryException`, `ENOMEM`, `Out of memory: Killed process N`) | retries once with **double** the ceiling, if double (or what the node cap allows) is more than it already had; waits in the queue if needed |
| `timeout` | the time limit boxd gave the gate expired (it knows by its own clock, not by the output): it beats `memoria` even if there was also an OOM, and the diagnosis says so anyway. Without that, an exit 124 or the time limit mark in the output only count if there is no OOM evidence, because the gate itself can produce both | no retry |
| `red` (network) | a network errno or message (`EAI_AGAIN`, `ECONNRESET`, `ETIMEDOUT`, "could not resolve host", NU1301) | retries once |
| `codigo` (code) | red tests (jest, vitest, dotnet test, playwright, go test: names are extracted), compile or lint errors | no retry: "3 tests failed: X, Y, Z" |
| `credencial` (credential) | 401/403 from npm or git, "Authentication failed" | no retry |
| `detenida` (stopped) | docker got a stop, kill or rm that ended the box during the gate or its wait, with no `oom` event, `OOMKilled` or `oom_kill` | no retry, no restart, nothing learned |
| `cancelada` (cancelled) | boxd got Ctrl-C, `kill` or the end of the session during the gate | stops the gate inside the box, gives the memory back and publishes nothing; no retry, nothing learned, and it does not count as a failed publish |
| `desconocida` (unknown) | none of the above | no retry |

What boxd sees from outside the gate (docker, the cgroup, its own time limit cut) comes before any text in
the output. The text marks are shaped patterns, not loose words: a package registry URL, "request to
https://", "killed process" or "memory limit" in a gate's output no longer classify it as network or memory.

**Memory.** The diagnosis starts with `oom (gate X, limit Y MB)` and the same line stays at the end of the
gate output (`[boxd] oom (...)`), with what docker or the cgroup said. If the ceiling cannot go up (the gate
already ran at the node's cap) there is no retry, because it would die the same way: the diagnosis says how
much it ran with and which option sets the cap. Nor if the box could not be restarted. The ceiling it died
with stays in `picos.json` even without a retry (only the first death of the run: if the retry at double also
dies, that one is not recorded, so that a branch with a leak does not make the whole repo over-ask).

**Expired time limit.** boxd runs the gate as leader of its own process group inside the box and records the
group in `/tmp/.boxd-gate-<run>`. When the limit expires it sends SIGKILL to the group, as root, and waits up
to 10 s for `ps` to show none alive; only then does it cut the `docker exec`, release the node's memory
reservation and return control. The output says whether it confirmed it; if it could not (`could NOT confirm
that its processes ended`), the diagnosis warns that memory may still be taken. If `ps` fails inside the box
it is not taken as confirmed: not seeing processes is not knowing they ended. A process that left the group
(a daemon with `setsid`) is not reached. A timeout is not retried.

**Unknown cause.** The diagnosis adds what the output does say, without inventing a cause: that there are
"N passed" and no red test (the exit does not come from a test), that the gate command warns the test report
is missing (that message is written by the harness script, not boxd), that the box died without OOM, and the
first line shaped like an error.

A gate's output is kept in a 16 KB ring buffer: boxd never holds more than the tail in memory, which is what
gets read from a red gate.

The first memory or network failure and its retry do not add to `fallosSeguidos` (consecutive failures):
publish sees a single result. Code, credential, unknown, timeout, a second memory or network failure, or a
memory one that could not be retried leave `fallo.escalado = true` (the phase does not change: the agent keeps
iterating with `step`). When the gate passes, `fallo` is cleared. A red that was already on the base
(`baseline`) is not a failure.

## Harness on a live box

The harness is copied to the state at creation, so a later change did not reach an existing box without
`box remove` and `box create`. `boxd harness --wi ID --config FILE` takes it there:

- Only `cmd` and `memMb` of the gates the box already has, by name. New or removed gates, `hard`,
  `timeoutSec`, setup, rules and PR target are listed as not touched and still require creating again.
- If a gate's `cmd` changes, its base entry (`baseline`) is removed: that red belonged to the previous
  command and does not excuse the new one.
- Without `--apply` it shows the difference. With `--apply` it saves it; it takes effect from the next gate. A
  `harness` event is left with the file's hash and what changed.
- The file must be outside the box's worktree (the agent writes there; symlinks are resolved). With a gate
  running it answers `en_curso`. It does not apply to a ready or closed WI.
- There is no role yet: anyone who can run boxd on the node can run it.

## Cooling

`boxd cool --apply` (timer every 5 min) stops a box's container when all of these hold: there is no boxd gate
(WI lock, ticket running or queued), there are no work processes in the box (only init/sleep), there are no
processes in the agents' container (`clone-container`) that name its worktree, the `EnfriarPermitido` rule
(cooling allowed) lets it (with the stage just observed in the worktree, not the stored one) (no gates or
publishing, no live claude/codex/orcad) and the last activity (branch file touched, end of the last run, last
event) is older than `cool-min` minutes (30; 0 turns it off). If that worktree's agent measures below 1% CPU
and did not write in that period either, it counts as idle. If CPU cannot be measured, it is not cooled. The
worktree stays and the RAM is freed. The state says `enfriada` and `enfriadaDesde`. `step`, `prepare`,
`publish` and `resume` start it on their own (and rewrite its DNS); if the container does not exist, they say
so.

## Times

`boxd times` reads the state and does not modify it. Three numbers:

- **Box hours:** the sum of each WI's work. Two boxes in the same hour add up to two.
- **Wall-clock hours:** the union of those stretches. It is the part of the day when at least one box was
  working.
- **Parallelism:** the difference. It is not a billable hour; it says how many boxes overlapped.

A session is cut when more than 30 minutes pass without a work event (the same period as cooling).
`inactiva` stage, `sin-cambios` and cooling do not lengthen the session: they are the clock noting that nothing
happened. The **span** (from the first mark to the last, including `actualizado`, updated) is printed to be
seen and is not used: a box left open overnight did not work overnight.

The ring holds 50 events. From now on each work event also extends `sesiones` (sessions) and `abierta` (open),
and that is not trimmed. An old WI whose first event is no longer `admitido` comes out `recortado: true`
(truncated): its box hour is a floor, the beginning is missing. The median of finished ones only looks at
`listo` or `cerrado` phases.

## Burn

When a box is really finished, nothing of it remains on the node: the work is remote.
`close --docker --apply` confirms the merge in the tracker and burns; `burn --wi ID` and `burn --closed` do it
by hand, and without `--apply` they only list. Nothing detects on its own that a `listo` box's PR was merged:
someone (or a future timer) runs `close --output execute --docker --apply`; without `--output execute` the
tracker is not read and `close` answers `sin_pr`.

Deleted: the container `box-<id>` with its anonymous volumes, the worktree (the whole directory, with
`node_modules` and `.caja/`; in an old-model box, first `git worktree remove --force` as the owner, and the
local branch in the clone), the WI's boxd repo (`<state-dir>/repos/<id>.git`) and the workspace's
`_capturas/<id>`. In an own-clone box, "published" is verified against the state's outgoing branch on the
remote, which is where boxd pushed. Before authorizing the deletion it also checks the box's index against its
commit: what is only staged (a submodule included) is unpublished work (`cambios_sin_publicar`). It fails
closed: a worktree without `.git` and with files is not deleted (`git`). "Published" is checked against the
real remote (`ls-remote` to the harness URL: the branch tip, or being contained in the tip of `prTarget`) or
with the merged commit the tracker confirmed; the clone's `refs/remotes` prove nothing. The worktree entry and
local branch of an old-model clone are deleted by editing files, confined to the inventory's clone. That is
the closed list of leftovers outside the worktree (`restosConocidos` in `quemar.go`): boxd creates nothing
else per WI outside (its reports and evidence go to `<worktree>/.caja/`). Any other entry in the workspace
root with the id as a word in the name (`description-<id>.md`, `e2e-<id>`, `<repo>-<id>.bundle`) is **not
deleted**: it appears in `restosNoReconocidos` (unrecognized leftovers) for a person to decide. Without
`WORKSPACE` in `box.env` (or with a `worktrees-root` that is not `WORKSPACE/wt`) nothing outside the worktree
is looked at. If the worktree was already gone, the WI's branch is still deleted in
`<workspace>/<tracker.repo>`, with the same publication check (`close` records the commit the tracker
confirmed). The state is left as a tombstone: `id`, `fase`, `pr`, `quemada`, `quemadaTs` and one event.

Nothing is deleted (and `quemaBloqueada`, burn blocked, is left with the reason) if: the worktrees root is
missing (`worktrees-root`, or `WORKSPACE/wt` from `/etc/agent-box/box.env`), the worktree is not a direct child
of that root, another live WI uses the same worktree, there are uncommitted files, or HEAD is not published (it
is not the merged commit the tracker confirmed, it is in no known remote branch and `ls-remote` does not see
it).

## Panel

`boxctl panel` (and `boxctl panel --serve`) reads two sources and writes nothing: the tool that opens the
sessions (repo, branch, status, terminals, tracking) and boxd's state directory (phase, stage, repo, last
gate, what is missing). `boxctl nodes` shows each node's capacity. Format in [contract.md](contract.md).

The panel sorts each box into one of four columns, and it leaves each one on its own:

| Column | Enters | Leaves |
|---|---|---|
| In boxes | `admitido`, `trabajando`, `frenado`, `escalado` | green `publish` |
| Ready for QA | `listo` with an open PR | the PR is merged or abandoned |
| Deploy | merged PR | healthy in prod, or "archive" |
| Archive | healthy in prod, abandoned PR, or archived by hand (panel only) | "restore" |

**What it is doing now** (activity), from most to least urgent: escalated or blocked; waiting for your answer
in Orca; running a gate; processing (box CPU >= 15%); editing (files touched less than 10 min ago); idle;
stalled (45 min without files or CPU); box off (no container).

**Ship verdict** of a ready box: `shipear` (ship) only if the five chips are green.
- Gates: the `publish` run, all green. A green gate with a non-zero exit (failures already on the base) shows
  amber.
- E2E: the `.caja/e2e.json` report read from the worktree (jest, Playwright or the `pasos` summary): at least
  one passes, none fails, and it is not older than the outgoing run.
- AC: the criteria of the WI's `AcceptanceCriteria` field, one per `<li>` (or per line), numbered AC1..ACn if
  the text does not carry its id. Covered = an e2e test that passed cites that id in its title. The program
  verifies it against the report; the agent does not declare it.
- Review: verdict approved on the same commit the PR has (`lastMergeSourceCommit`).
- PR: open, not a draft, no changes requested.

Something not read never counts as green: it stays `incompleta` (incomplete).

**Evidence gallery**: what the box leaves in the worktree's `.caja/evidencia/` (images, videos, traces, text),
up to two folder levels. The criterion id in the name (`AC2-retry.png`) links it to the AC. It is read over
ssh, read-only, on demand. With `reglas.informe`, `publish` writes `.caja/informe.html`: a one-screen board
(PRs on the left, screenshot in the center, note and gates on the right). The same `feature` gathers several
work items; each keeps its own evidence. Without that HTML from this run the verdict is not `shipear` and
`boxctl approve` does not vote. The file does not approve the PR.

**Deploy follower** (`boxctl deploy`, and the panel's Deploy column): for each published box with a merged PR,
in each environment of `~/.config/agent-box/despliegue.json`
([example](../config/despliegue.json.example)):

1. image: the first infra repo commit `Update <x> image to <ref>:<build>` after the merge (to `qa`; for prod,
   to the first `qa -> main` PR completed afterwards). It is inferred by time order: the build does not carry
   the SHA. Without an image 20 minutes after the merge, an alert (the CI or the image registry).
2. Argo: the app runs that build or a later one, and the service's Deployment is Synced/Healthy. Two builds
   living together or a Degraded Deployment is an alert.
3. Card: if the change is healthy in an environment and the WI's environment field says an earlier one, it
   proposes it; with `boxctl deploy --apply` it moves it forward. If the card says an environment the change
   did not reach healthy, it warns. The field, the order of its values and the qa and prod values are configured
   per WI type in `ambienteWI` of `despliegue.json`; without that key the card is not compared (the panel says
   "environment not configured"). It never syncs Argo or touches the infra repo.

## What is missing or not implemented

- **Gates run on files the box can change.** `publish` pins the commit, refuses with versioned files
  uncommitted and rechecks `HEAD` at the end. A file changed and restored during the run, or an untracked one
  that influences a gate, is not seen. It is closed by running them in a new container over a checkout of the
  pinned commit.
- `testsConCodigo` measures against the creation commit: if the branch brought newer commits from `prTarget`,
  their files are counted.
- Making `publish` stop on a criterion without a test when the harness does not turn on `reglas.planE2E` (with
  the rule it is required; without it the panel shows it and the clock does not), and pinning the catalog
  journeys (`PinCatalogo` exists as a function, it is not exposed in the CLI).
- Proving that the running build contains the merge by SHA (today it is inferred by time order).
- Automatically routing the sessions that carry a WI to their box (`orca-agent-shell` does not: a WI's box is
  added by hand as one more SSH host).
- A box image without a logged-in `gh` or sudo, and a contents-only token inside.
- LLM judges as an additional veto. The clock is the command with an exit code; judges could be added later
  without being the lock.
- The `github` provider has tests of the commands it builds, but it has never been run against GitHub.
- After restarting a box that died from memory, bringing back up what the setup left running inside: the harness
  does not declare services, so boxd does not know what to bring up. Today it restores DNS and says so in the
  diagnosis.
- Killing, when the time limit expires, what left the gate's process group.
- `harness` and `unblock` without a role: anyone running boxd on the node can use them.
