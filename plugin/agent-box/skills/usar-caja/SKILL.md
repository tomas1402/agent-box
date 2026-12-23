---
name: usar-caja
description: Use when a work item (bug, story, ticket) has to be solved with agent-box, or when asked in Spanish or English to "trabajalo en una caja", "abrí una caja para el 123", "mandalo por el reloj", "publicá el PR", "work on it in a box". Takes the work through a boxd box end to end — create, prepare, refinement with an e2e plan, e2e first, implementation, review by another agent, dry run and publishing. boxd opens the PR, never the agent.
---

# Work a work item in a box

You orchestrate. You do not open the PR, do not comment on the ticket and do not decide that the tests passed:
`boxd` does that by running the gates from outside. Your job is that they arrive green.

`boxd` reads its options from `~/.config/agent-box/boxd.conf` (image, runtime, docker), or from the file named
by the `AGENT_BOX_CONF` variable if you were given one. If `boxd list` fails because it cannot find `boxd`, ask
the person to run `make install` in the agent-box repo. `boxd help` lists all the verbs.

## Before you start

You need four things. If one is missing, ask; do not invent it.

1. The work item's number and title.
2. The worktree: the repo's own clone (`git clone URL DIR`), on the working branch. If it is a `git worktree`,
   box creation turns it into its own clone right there, with whatever is uncommitted.
3. That repo's harness: the JSON with its gates. Do not write it yourself or edit it to make something pass.
4. The story's acceptance criteria, one per line with its key (`AC1: ...`), and the load thresholds if the story
   brings them. They are what gets refined in step 3.

## Path

1. **Create.** `boxd --apply box create --wi ID --worktree DIR --config HARNESS --title "TITLE"`
2. **Prepare.** `boxd --apply prepare --wi ID` installs dependencies inside the box.
3. **Refine.** This step decides whether the e2e will be any good. See the section below. It ends with a plan
   validated by boxd and approved by an automated reviewer; without that, `boxd step` and `boxd publish` stop
   (if the harness has `reglas.planE2E`).
4. **E2e first.** Write (or delegate) the plan's journeys, and run their gate with
   `boxd step --wi ID --gate NAME`. Each journey has to fail (`ROJO`, red, on the gate line and
   `paso: gate_rojo`), and for the right reason: read the end of the output boxd shows. boxd records per AC what
   it saw in its steps; `publish` refuses (`sin_rojo_inicial`) if some AC never failed before passing. An e2e
   that never failed proves nothing.
   - **Each criterion, cited.** The title of each e2e test carries the id of the criterion it proves (`AC1`,
     `AC2`, in ticket order if the ticket does not number them):
     `test("AC2: 4xx rejection, the client can retry", ...)`. The panel crosses those ids with the ticket's
     criteria and with the gate report; a criterion no approved test cites is left "sin test" (untested).
   - **Evidence you can see.** At the point where the test demonstrates the criterion, leave the proof in the
     worktree's `.caja/evidencia/`, with the id at the start of the name: a screenshot
     (`await page.screenshot({ path: ".caja/evidencia/AC2-retry.png" })`), a Playwright video or trace, or for
     an API e2e the request and response (`.caja/evidencia/AC1-response.json`). The panel shows it as a
     gallery. It is not committed.
5. **Implement.** A single writer per worktree. If you delegate, the brief says: the goal, the files it may
   touch, what it may not do (push, PR, tracker, editing the harness) and the evidence it must return. Tests are
   run with `boxd step`, which runs them inside the box; not on the machine. `step` sees the worktree as it is,
   with or without a commit. When the gates pass, commit: review and publishing are about a commit.
6. **Review.** Read the diff yourself, not the writer's summary. If the harness requires a verdict, someone
   other than the author gives it (another agent, if possible another model, or a person):
   `boxd verdict --wi ID --approve --by NAME --note "what was checked"`, or `--reject --note "reason"`. NAME is
   who actually reviewed. It cannot be the name or email of the commit's author. With `reglas.informe` the note
   is mandatory and `publish` writes `.caja/informe.html`: a one-screen board, with the screenshot in the
   center. If several WIs are a stack, the same `"feature"` (and `"orden"`) in each harness gathers them in that
   board, each PR with its evidence. It holds for that commit: a new commit needs a new review.
7. **Dry run.** `boxd --apply publish --wi ID` runs all the gates and writes nothing. Repeat until
   `ensayo_verde`.
8. **Publish.** Only with the person's go-ahead to push the branch. Then:
   `boxd --apply --output execute publish --wi ID --description FILE`. `execute` works for any provider. The
   description is optional but worth it: a Markdown file, kept outside the repo, with a `## Qué cambia` section
   ("what changes") and a `## A tener en cuenta al revisar` section ("what to keep in mind when reviewing");
   write those two headings exactly like that, in Spanish: boxd copies those sections into the ticket comment
   along with the e2e and the gates. With `--output execute` you need `--docker` (otherwise `sin_docker`). boxd
   pushes the commit it pinned at the start (the verdict's), from its own repo and to the branch it computes
   (the one recorded at creation or `branchPrefix`+ID, never `main`/`qa`/the PR target), fast-forward and with
   the identity of whoever ran `sudo`; it reuses the PR if it already exists and is at that commit, or opens
   it, and comments once. Do not commit while `publish` runs: if HEAD changes, nothing goes out
   (`sha_cambio`). It also attaches the e2e report to the work item and comments the table of AC, journey,
   initial red and final green. If it stops, the reason is on the error line: read it before retrying.
9. **Approve, with consent.** Show the person the box's verdict (`boxctl approve --wi ID` without `--apply`
   says what it would vote and why) and ask whether they approve the PR. Only with their explicit yes in that
   message: `boxctl approve --wi ID --apply`. It votes "approved" and keeps a record; it does not merge. A
   `frena` or `incompleta` (stop, incomplete) verdict is not approved: it gets fixed. The person can also
   approve with the panel button.
10. **Close.** Give the person the PR link boxd prints and `boxd --apply box remove --wi ID`. If the harness has
    no tracker (`"provider": "ninguno"`), boxd leaves the work item `listo` (ready) without opening a PR: say
    so, without inventing a link.

## Refine: one journey comes out of each AC

A poor refinement produces a poor e2e, and a poor e2e lets incomplete work through. Tokens are spent here on
purpose: it is cheaper than finding out in QA that the e2e proved nothing. Nobody approves the plan by hand; an
automated reviewer does, so the plan has to stand on its own.

**1. Pass the criteria to boxd (whoever orchestrates does it, from the host).** A file
`{"acs": ["AC1: ...", "AC2: ..."], "carga": {"p95Ms": 500}}` outside the repo, and
`boxd refine --wi ID --acceptance FILE`. `carga` (load) is optional and only overrides what the story brings.
The plan does not declare its own criteria: if it did, it would certify itself.

**2. Read the whole story, not just the ACs.** As a/I want/So that says who uses the change and what for. If an
AC admits two readings, or cannot be observed from outside ("the system is fast"), do not interpret it: ask, or
propose a measurable version and leave it written in the journey's title.

**3. One journey per AC, titled `AC<n>: <text>`.** It is the key boxd uses to join the red, the green and the
board table; without the prefix the AC is left without evidence. A journey is an end-to-end path of whoever uses
the system (open the screen, call the real endpoint, read the result), not a test of a function. If an AC needs
several checks, they are steps of the same journey; boxd rejects two journeys for the same AC.

**4. Negative cases inside the journey.** For each AC ask what happens if it is not met: the user without
permission, the data that does not exist, another tenant's data, empty or huge input, the downstream service
that does not answer. Every AC that touches customer data carries the step "tenant B does not see tenant A's
data" (in a multi-tenant system it is not optional). An AC with only the happy path is not approved.

**5. Class, stack and data of each journey.**

| Class (`clase`) | When | What it declares |
|---|---|---|
| `funcional` (functional) | One service, one screen or one endpoint | `stack` with that service |
| `compuesta` (composite) | Crosses services (front + API + core) | `stack` with all of them, at least two; and the AC is proven by actually crossing them |
| `carga` (load) | The AC is about volume, time or concurrency | `datos.tenants`, `datos.volumen` and `umbrales` (thresholds) |

The `stack` is always local: docker compose or the equivalent architecture, with fixtures or generated data.
Never QA, a shared environment or real customer data. boxd rejects a stack with a non-local host. If the harness
declares `stack.servicios`, the journey only names those. `datos` says which fixtures it needs (named,
reproducible), the volume and the number of tenants: without concrete data the journey cannot be built and the
plan does not pass validation.

**6. Load: thresholds and volume.** They come from the story. If the story does not bring them, boxd's default
applies (p95 < 1 s, 0% errors, 3 tenants x 100,000 records), which the repo or the story may override. Do not
invent looser thresholds so that it passes: if the default makes no sense for this AC, say so in the plan and
ask for the story to define it. The `carga` gate leaves a summary JSON (p95, error rate, throughput, tenants and
records) and boxd compares it with the thresholds; a volume lower than declared does not count. The data
generator runs in the local stack, not against QA.

**7. Cost.** Each journey estimates `costo` (cost) in hours and tokens. Building a composite stack or a load of
hundreds of thousands of records costs: put it in plain sight, do not hide it. Run time counts: a 40-minute load
gate needs its `timeoutSec` in the harness.

**8. Effort.** If what you discovered (composite stack, load, data that does not exist) changes the size of the
story, add `"effort": {"actual": N, "propuesto": M, "motivo": "..."}` (current, proposed, reason) to the plan.
boxd does not write it to the board: the person decides at planning.

**9. Write `.caja/e2e-plan.json`:**

```json
{"journeys": [
  {"titulo": "AC1: the user sees their orders and only theirs",
   "clase": "compuesta", "stack": ["front", "api", "core"],
   "datos": {"fixtures": ["user-a-with-40-orders", "user-b-other-tenant"], "tenants": 2},
   "costo": {"horas": 3, "tokens": 120000}},
  {"titulo": "AC2: the list of 100,000 orders loads in under 1 s",
   "clase": "carga", "stack": ["api", "core"],
   "datos": {"fixtures": ["order-generator"], "tenants": 3, "volumen": 100000},
   "umbrales": {"p95Ms": 1000, "errorPct": 0},
   "costo": {"horas": 5, "tokens": 200000}}
 ],
 "effort": {"actual": 3, "propuesto": 8, "motivo": "composite stack and load"}}
```

**10. Validation and reviewer.** `boxd plan validate --wi ID` checks without judging: each AC has its journey,
none empty or duplicated, all with stack and data, and load ones with thresholds (they inherit the default if
they do not bring them). It prints all problems together; fix and repeat. With the plan validated, another agent
(not the one who wrote it) critiques it against the ACs: is each AC really proven and not sideways? are the
negatives there? is the data enough? is the stack the honest minimum? And records it:
`boxd plan verdict --wi ID --approve --by reviewer-agent`, or `--reject --note "reason"`. The approval holds for
that file: if you touch it again (`plan_cambiado`), it has to be validated and reviewed again.

## An urgent bug

If the person says it is urgent and the harness declares `urgente`:

1. `box create ... --urgent` and `prepare`. No refinement or e2e plan.
2. Write the test that reproduces the bug and run `boxd step --wi ID --gate repro`: it must come out red.
3. Fix it and run `boxd publish --wi ID --urgent`. It opens the PR as a **draft**: give the person the link and
   say it cannot be merged yet.
4. Without waiting for anyone: review by another agent (`boxd verdict`) and `boxd publish --wi ID`. It runs
   everything and takes it out of draft. Only then is it ready.

If boxd says `urgente_excluido`, the fix touches a sensitive area: create again without `--urgent`.

## Work without a work item

Do not invent a WI or stop to ask for one: use an id that says what it is (`fix-login`) and `--title`. If the
harness requires an e2e plan, you write the criteria for `refine --acceptance` from the request and show them to
the person. The PR goes out unlinked. If it later deserves one, create it and link the PR. For several boxes of
the same WI, `123-api` and `123-web` both hang from 123.

## When something stops

| boxd says | What to do |
|---|---|
| `gates_rojos` | Read the end of the gate output boxd shows, fix, and again |
| `sin_dependencias` | Disk cleanup deleted `node_modules` from an idle worktree. Run `boxd prepare` and continue; the code is intact |
| `sin_rojo` | Urgent lane: boxd did not see the test that reproduces the bug fail. Run `boxd step --gate repro` without the fix |
| `urgente_excluido` | The fix touches a sensitive area: normal box |
| `pr_abierto` | The PR is no longer a draft: `publish` without `--urgent` |
| `sin_tests` | The commit changes code and brings no tests: write the test and **commit it** (an uncommitted test does not count), do not disable the rule. It is measured from the creation commit |
| `sin_veredicto`, `veredicto_viejo` | The review of this commit is missing (step 6) |
| `veredicto_autor` | `--by` is the commit's author. Someone else has to sign |
| `reglas_git` | boxd could not read the branch, the commit or its author with git, and without that it does not evaluate the rules. Look at the detail (broken repo, creation commit that no longer exists); there is no way to skip it |
| `worktree_enlazado` (on `box create`) | The directory is a `git worktree` and could not be turned into its own clone; the message says why (a half-done merge, for example). Solve it or use `git clone`. If the box already existed, the person runs `boxd --docker --apply migrate --wi ID` |
| `rama_protegida`, `rama_invalida` | The outgoing branch would be `main`, `qa`, the PR target or an invalid name. Do not change it yourself: report it |
| `entrega` | boxd could not bring the box's commit into its repo (broken bundle or repo, shallow clone). Pass the detail to the person |
| `sha_cambio` | HEAD changed while the gates ran. Repeat `publish` (and the verdict, if the harness requires it) without committing in between |
| `arbol_sucio` | There are modified versioned files not committed: what the gates run is not what goes out. Commit (and ask for a verdict again if the harness requires it) or discard the change |
| `sin_remoto`, `remoto_no_permitido` | The harness does not say which repo is published to (missing `tracker.orgUrl`/`project` or `tracker.remote`), or the URL is not https to the tracker's repo. Whoever maintains the harness fixes it: report it. The clone's `origin` does not count |
| `clon_no_confiable`, `alternates` | boxd cannot locate the clone of an old box, or the clone declares objects in another directory. Report it; do not touch `.git` |
| `sin_datos` | The box is off and boxd does not have its last commit: `boxd resume --wi ID` |
| `migracion_rota` | A migration failed and could not roll back. Do not publish or retry: pass the detail to the person (`boxd status --wi ID`) |
| `sin_docker` | `--output execute` without `--docker`. The real output runs the gates in the box |
| `pr_otro_commit` | The branch's open PR is not at the commit boxd pinned. Repeat `publish` once; if it persists, someone pushed to the branch from outside: report it |
| `caja_sucia` | The box has a forbidden mount (the docker socket, or a `.git` that is not its worktree's). Do not fix it yourself: report it |
| `veredicto_sin_nota` | The informe rule requires a note of what was checked |
| `informe_sin_plan`, `informe_sin_evidencia` | The plan or a file per AC in `.caja/evidencia/` is missing (png if the journey touches a screen). Without that there is no `.caja/informe.html` and it is not published |
| `e2e_ausente`, `e2e_viejo`, `e2e_rojo` | The e2e gate did not leave its report in this run, or has red or skipped tests |
| `credencial_en_la_caja` | The box has a token in its environment. Do not remove it yourself: report it |
| `credencial_vencida`, `credencial_ausente`, `red_caida`, `preflight_error` (on `box create` or `prepare`) | Stop and give the person boxd's message as is. Do not continue some other way (ssh clone, tar, gates by hand), do not look for the credential and do not use `--skip-preflight` |
| `presupuesto`, `en_curso` | Another run is using the RAM. Wait and retry |
| `boxd: en cola, posición N` (queued, position N; stderr) | The node has no memory for the gate yet: boxd waits on its own. Do not cut it or run it by hand |
| Red gate with `fallo.causa` `memoria`, `red` or `timeout` | boxd already retried once. If `fallo.escalado`, give the person `fallo.diagnostico` as is (`boxd status --wi ID`) |
| `caja_ausente` | The box container does not exist: report it, do not recreate it yourself |
| `plan_sin_validar`, `plan_sin_veredicto`, `plan_rechazado`, `plan_cambiado` | The e2e plan is missing or changed: step 3 |
| `plan_invalido` | Validation lists the plan's gaps: fix them all and repeat |
| `sin_rojo_inicial` | An AC never failed in a `boxd step`: run its e2e before implementing |
| `ac_sin_verde` | The final e2e report has no green for that AC (or it is skipped) |
| `carga_umbral`, `carga_sin_reporte`, `carga_vieja`, `carga_formato` | The load gate did not leave a fresh report that meets the plan's thresholds |
| `adjunto` | The e2e report could not be uploaded to the work item: report it, do not retry in a loop |
| `escalado` | Three failures in a row on the same gate. Stop and tell the person what you tried; only they run `boxd unblock` |

## What is not done

- Editing the harness, skipping or marking a test `skip`, or lowering a rule so that something passes.
- Pushing, opening the PR or writing to the tracker outside `boxd publish`.
- Saying "done" without having seen `ensayo_verde` or `publicado` (published) in boxd's output.
- Putting credentials in the box.
