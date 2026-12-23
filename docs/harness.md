# The harness: gates, rules and trackers

The harness is the JSON file that tells `boxd` what to run and what to require before letting a change
out of a repo. It lives **outside** the repo being changed, so the agent cannot edit it. `boxd` copies it
when it admits the work item; if you change it afterwards, run `box create` again.

The old Spanish command names still work. Harness keys, error codes and values keep their original
Spanish names.

Full examples: [`harness.node.json`](../examples/harness.node.json) and
[`harness.node-mongo.json`](../examples/harness.node-mongo.json).

## Keys

The harness is JSON without comments. Each gate needs `name` and `cmd`. With a `tracker` other than
`ninguno` (none), `publish` also requires `prTarget` and `tracker.repo` (`tracker_incompleto` if missing).
Everything else is optional.

| Key | What it is |
|---|---|
| `setup[]` | Commands `boxd prepare` runs inside the box (install dependencies, warm caches) |
| `gates[]` | `{name, cmd, hard, timeoutSec, memMb}`. Only the `hard` ones decide the outcome. Default `timeoutSec`: 1800. Without `memMb`, `boxd` asks for the peak of the last green run plus 30% |
| `urgente` | `{gates, repro, excluir}`: the short gates of the [urgent lane](clock.md#urgent-lane). Without this key, `--urgent` is refused |
| `e2e.artifact` | JSON report (Playwright or jest) the e2e gate writes on every run. It is the evidence |
| `reglas.testsConCodigo` | A branch that touches code touches tests or e2e |
| `reglas.veredicto` | Review by someone who is not the author, on the exact commit |
| `reglas.planE2E` | E2e plan per AC (acceptance criterion), red before green and a table on the ticket (see below) |
| `reglas.informe` | Review note, one file per AC in `.caja/evidencia/` and the board `.caja/informe.html` |
| `feature`, `orden` | Optional. The same `feature` gathers several work items into one report, sorted by `orden` |
| `stack.compose` | Compose file of the local stack, relative to the repo |
| `stack.servicios[]` | The only service names a journey may put in its `stack` |
| `stack.destinos[]` | URLs the gates hit; all must be local |
| `carga.reporte` | Where the load gate leaves its summary report |
| `carga.defaults` | `{p95Ms, errorPct, tenants, registros}`: override `boxd`'s load thresholds for this repo |
| `prTarget` | Target branch of the PR |
| `branchPrefix`, `prTitlePrefix` | Prefix of the branch and of the PR title |
| `tracker` | `{provider, repo, orgUrl, project}` (see below) |

`e2e.artifact` stays uncommitted in the worktree: add it to your `.gitignore`. The same `feature` on
several work items builds a single board, in `orden` order.

## Rules

Besides the gates there are process rules, turned on in the harness (`"reglas"`, rules), which the agent
cannot skip because `boxd` checks them before running anything:

| Rule | What it requires | If not met |
|---|---|---|
| `testsConCodigo` | A branch that changes code also changes tests or e2e. If the commit is already in `prTarget`, it is measured from the commit at box creation | `sin_tests` |
| `veredicto` | Someone who is not the author approved exactly this commit. If git names the author, `--by` cannot be that name or email | `sin_veredicto`, `veredicto_viejo`, `veredicto_autor` |
| `informe` | Also: a review note, one file per AC in `.caja/evidencia/` (a screenshot if the stack has front, web, ui, browser, pantalla or cliente) and `.caja/informe.html` written by boxd | `veredicto_sin_nota`, `informe_sin_plan`, `informe_sin_evidencia` |
| `planE2E` | An e2e plan with one journey per AC, validated by `boxd` and approved by a reviewer; each AC failed in some `step` before passing | `plan_sin_validar`, `plan_sin_veredicto`, `plan_cambiado`, `sin_rojo_inicial`, `ac_sin_verde` |
| (with a load journey) | A load report from this run that meets the plan's thresholds and volume | `carga_sin_reporte`, `carga_vieja`, `carga_umbral` |
| (always) | The e2e left its report in this run, with no red or skipped tests | `e2e_ausente`, `e2e_viejo`, `e2e_rojo` |
| (always) | The box has no credentials | `credencial_en_la_caja` |
| (always) | Three failures in a row on the same gate block until a person unblocks. An incomplete report does not count | `escalado` |

The review is recorded by whoever reviews, from outside the box, and holds for one commit:

```bash
boxd verdict --wi 123 --approve --by "ana"
boxd verdict --wi 123 --reject --by "ana" --note "the empty list case is missing"
```

In the [urgent lane](clock.md#urgent-lane) only `testsConCodigo` and `veredicto` apply, and the verdict is
required before taking the PR out of draft, not before opening it.

## E2e plan per acceptance criterion

With `"reglas": {"planE2E": true}` a work item's path gets one more phase, **refine**, between
`prepare` and the code:

1. **The host passes the criteria, not the box.** A file outside the repo with
   `{"acs": ["AC1: ...", "AC2: ..."], "carga": {"p95Ms": 500}}` and
   `boxd refine --wi 123 --acceptance criteria.json`. `carga` (load) is optional and overrides the thresholds
   for that story.
2. **The box writes the plan** in `.caja/e2e-plan.json`: one journey per AC, titled `AC<n>: ...`,
   with `clase` (class: `funcional`, `compuesta` or `carga`, meaning functional, composite or load),
   `stack`, `datos` (data: fixtures, volume, tenants) and, for load, `umbrales` (thresholds).
3. **`boxd plan validate --wi 123`** checks the shape: each AC has one and only one journey, none for
   another criterion, all with a stack and data, composite ones with two services or more, and a local
   stack. Then **another agent** reviews it against the ACs and records it with
   `boxd plan verdict --wi 123 --approve --by reviewer-agent`. The approval holds for that file: if it
   changes, it has to be reviewed again.
4. **E2E red, then code.** Each `boxd step` reads the e2e report (jest or Playwright) and records per AC
   whether it failed or passed; the AC comes from the test title (`AC2: ...`).
5. **Publish** requires an initial red and a final green per AC, attaches the report to the work item and
   comments the table.

Load thresholds, from lowest to highest priority: `boxd`'s (p95 under 1000 ms, 0% errors, 3 tenants per
100,000 records), the harness `carga.defaults`, and `carga` in the `refine` file. `boxd` does not bring up
the stack or run k6: the harness gate does; `boxd` validates the summary report
(`{"p95Ms", "errorPct", "throughput", "tenants", "registros"}`, or k6's `--summary-export` with `tenants`
and `registros` at the root). The full design is in
[`clock.md`](clock.md#e2e-evidence-per-acceptance-criterion).

## Trackers

`tracker.provider` in the harness picks the integration. `boxd` stores no credentials: it uses the
provider's CLI, which holds your session.

| `provider` | CLI | Work item | Notes |
|---|---|---|---|
| `github` | `gh` | An issue in `tracker.repo` (`owner/repo`) | The PR references the issue |
| `azure` | `az` | An Azure Boards work item | `orgUrl` and `project` optional; the PR gets linked; with `orgUrl`, the e2e report is attached to the WI |
| `ninguno` (none) | — | — | The gates decide; nothing is commented or opened |

Adding another one (GitLab, Jira) means implementing the `Proveedor` interface in
[`boxd/internal/reloj/proveedor.go`](../boxd/internal/reloj/proveedor.go): three functions that build commands.

## Gates that do not punish old debt

In a real repo, lint and tests already come with broken things. Two tools mounted into the box
(`--tools caja/herramientas`) solve that without loosening control:

- [`lint-diff.js`](../caja/herramientas/lint-diff.js): fails only on errors in lines the branch added or changed.
- [`jest-nuevos.js`](../caja/herramientas/jest-nuevos.js): if a test fails, it also runs it on the base
  branch. What already failed there is reported; what the branch broke blocks.
