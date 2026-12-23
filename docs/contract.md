# `boxctl` contract (v1)

`boxctl` is the canonical interface to the agent box. The MCP server, the plugin, the skills and the
orchestrator scripts are wrappers: they have no logic of their own, they call `boxctl --json` and decide
based on `ok` and `error.codigo` (error code). Formal schema: [`contrato.schema.json`](contrato.schema.json).

The old Spanish command and flag names still work. JSON keys and stored values keep their original
Spanish names.

## Stability rules

- `contrato` (contract version) is an integer. Adding fields or verbs does **not** bump it; removing a
  field, code or exit code, or changing its meaning, **does** (and the old one coexists for one cycle).
- Error codes and their exit codes are never renumbered: new ones are only added at the end.
- With `--json` there is exactly one JSON object on stdout, also for argument errors or unexpected
  exceptions. stderr is for humans.
- Operations that change something leave a line in the node's `/var/log/agent-box.jsonl`
  (`ts, op, resultado, quien, ...`: timestamp, operation, result, who). Never secrets.

## Envelope

`ok` is the outcome, `operacion` the operation (it keeps the original Spanish verb name), `datos` the
data, and `error` carries `codigo` (code), `mensaje` (message) and `detalle` (detail).

```json
{"contrato": 1, "ok": true,  "operacion": "estado", "datos": { ... }}
{"contrato": 1, "ok": false, "operacion": "caja-reiniciar",
 "error": {"codigo": "caja_ocupada", "mensaje": "there are 6 live agents ...", "detalle": {"agentes": 6}}}
```

## Where each verb runs

| Domain | Verbs | Where | Why |
|---|---|---|---|
| Node | `status`, `suites`, `clean`, `prune`, `box-restart`, `maintenance`, `logs`, `firewall`, `gc`, `salvage` | On the node, as root (`sudo`). From the Mac: `--node X` forwards them as `ssh <alias> sudo boxctl --json ...` | They need docker, `/proc` and the host workspace |
| Pool | `nodes`, `worker list`, `worker create`, `worker remove` | On the Mac | `orca` (worktrees, repos, agents) only exists there |
| Both | `version` | Anywhere | |

Exception: `clean --apply` from the Mac deletes the worktrees Orca knows about with
`orca worktree rm` and the rest with a remote `prune`. On the node, `clean --apply` skips Orca's
(`salteados[].motivo = gestionado-por-orca`: skipped, reason "managed by Orca") so as not to get out of sync with it.

## Operations

| Operation | Changes something | Data (summary) | Typical errors |
|---|---|---|---|
| `version` | no | `version`, `contrato` | |
| `status` | no | `alertas[{nivel, que: memoria-caja\|swap-host\|zombies\|disco\|deriva, valor}], nodo, ts, host{carga[3], nproc, totalGb, disponibleGb, swapUsadoGb, discoPct}, caja{estado, runtime, init, memGb, cpus, memUsadaGb, zombies, creada} \| null, capacidad{suitesCaben, workersCaben, agentes, memCajaGb, memLibreGb}, suites{ocupadas}, deriva[{campo, esperado, actual}]` (alerts, node, host load, box, capacity, config drift) | `config_invalida`, `permiso` |
| `suites` | no | `slots, ocupados[{slot, pid}], libres, agentes` (busy and free slots, agents) | |
| `clean [--apply]` | with `--apply` | `worktrees[{path, balde, tipo, rama, sucios, sinPush, inactivoDias, orca}], podables[], aplicado, podados[], salteados[]` (bucket, type, branch, dirty, unpushed, idle days; prunable, applied, pruned, skipped) | |
| `prune <path>` | yes | `podado{...}` | `worker_no_existe`, `operacion_invalida` (unsafe bucket or outside the workspace) |
| `box-restart [--force]` | yes | `recreada, agentesMatados, deriva[], salvados[]` (recreated, agents killed; runs `salvage --apply` first; if that fails, it stops unless `--force`) | `caja_ocupada` (there are agents and no `--force`) |
| `maintenance` | yes | `discoPct, podables, cajasHuerfanas[{nombre, hace}]` (orphan boxes) | |
| `logs [-n N]` | no | `lineas[]` (audit log objects) | |
| `firewall status\|apply\|confirm\|remove\|verify\|refresh [--deadman S]` | yes (except status/verify) | `accion, salida[]` | `dependencia_faltante`, `error_interno` (verification failed) |
| `gc [--scope memoria\|procesos\|disco\|todo] [--apply]` (memory, processes, disk, all) | with `--apply` | `alcance, aplicado, procesos?{memPct, alerta, acciones[{tipo: huerfano\|suite-tiempo\|suite-ram\|memoria-alta, pid, pids[], comm, args, rssMb, edadMin, motivo}]}, tmp?[], caches?[], adelgazados?{dias, aplicado, mb, recientes, ocupados[], fallos[{path, motivo}], worktrees[{path, mb, quietoDias, dirs}]}, worktrees?{podables, podados, salteados, fallos}` | |
| `slim [--days N] [--apply] [--root DIR ...]` | with `--apply` | same as `gc.adelgazados` (slimmed) | With `--root` it runs on this machine, without it being a node |
| `salvage [--apply]` | with `--apply` | `aplicado, ts, salvados[{path, rama, ref, commit?, pusheado, errorPush?}], fallos[], limpios` (saved, failures, clean) | |
| `nodes` | no | `nodos[{nombre, habilitado, orcaEnvironment, alcanzable, estado \| error}]` (name, enabled, reachable) | `config_invalida` (nodos.json missing) |
| `worker list` | no | `workers[{nodo, id, path, rama, repo, nombre, estado, host, terminales, actividad, seguimiento, agentes[]}]` | `dependencia_faltante` (no orca) |
| `panel [--serve] [--port 4319] [--state-dir DIR]` | no | See [Panel data](#panel-data) | |
| `approve --wi ID [--wi ID...] \| --shippable [--apply]` | with `--apply` | `aplicar, resultado[{wi, titulo, veredicto, ok, aplicado, comando? \| pr? \| error?}]`. Votes "approved" on the PR (with this machine's `az` or `gh`) only if the ship verdict allows it; does not merge. Each vote is recorded in `~/.local/share/agent-box/aprobaciones.jsonl` | `operacion_invalida` (no box awaiting approval matches) |
| `deploy [--follow [--every S] [--notify]] [--apply]` | with `--apply` | `aplicar, cajas[{wi, titulo, etapa, tono, texto, tarjeta{campo, valor, estado, aviso?, sinConfigurar?}, propuesta{campo, de, a} \| null, shipeo, mover?}], movidas[], argo[]`. Follows each published box: PR, image in the infra repo, Argo app and the card's environment (`despliegue.json`). With `--apply` it moves the card's environment forward | |
| `worker create --repo R --branch B [--wi ID] [--base origin/main] [--apply]` (`--node auto\|X`) | with `--apply` | `nodo, environment, repo, rama, base, wi, capacidad, aplicado, worktree?{id, path, rama}` | `capacidad_insuficiente`, `repo_no_registrado`, `nodo_inalcanzable` |
| `worker remove --worktree ID\|PATH --node X [--apply] [--force]` | with `--apply` | `nodo, worktree, balde, aplicado` | `worker_no_existe`, `worker_activo`, `worker_sucio` |

### Panel data

`ts, sesiones[] (with a terminal), abiertos[] (without a terminal), reloj[{id, fase, etapa, detalle, desde, ultimoCambio, archivos{codigo,tests,e2e,docs}, corrida{tipo, codigo, inicio, ms, gates[{nombre, verde, ms}]} \| null, fallosSeguidos, repo, ultimoGate, esperando[], huecos[], sesion?}], avisos[]`.

- Each session row: `repo, nombre, rama, estado, host, terminales, actividad, seguimiento, caja{wi, fase, etapa} \| null`
  (joined with the clock, `reloj`, by worktree path). `etapa` (stage) = `sin-cambios \| codigo \| tests \| e2e \| docs \| gates \| publicando \| inactiva`
  (no changes, code, tests, e2e, docs, gates, publishing, inactive); boxd writes it, not the agent.
- Also `cajas[]` (boxd's full state per box, from the Mac and from each node, with `nodo`, `titulo`, `rama`,
  `eventos[]` and `metricas{viva, memMb, techoMb, cpuPct}`) and `nodos[{nombre, alcanzable, vivas, techosMb, presupuestoMb, error?}]`.
  Nodes are read over ssh in a background thread (every 15 s): the panel does not wait for any of them.
- Also `prs[{provider, orgUrl, project, repo, ok (true \| false \| null while reading), error, prs[{id, titulo, url, origen, destino, borrador, aprobaciones, pidenCambios, estado (esperando \| aprobado \| cambios \| borrador), wi[]}]}]`:
  the open PRs of each repo that appears in the trackers, read with `az repos pr list` / `gh pr list` in a
  background thread (every 60 s, read-only). `estado` here is waiting, approved, changes or draft.
- Each box adds `pr{id, url, estado} \| null` and `prEstado` (`abierto \| cerrado \| desconocido`: open,
  closed, unknown), joined by branch == source branch.

## Capacity (a single formula)

Implemented in `boxctl.capacidad()` and replicated in `caja/gate-lock.sh`; a test checks that they give
the same result. Parameters in `box.env` (`AGENTE_GB`, `SUITE_GB`, `RESERVA_GB`, `SUITES_MIN/MAX`,
`WORKERS_MAX`).

```
suitesCaben  = clamp(floor((MEM_GB - agentes*AGENTE_GB - RESERVA_GB) / SUITE_GB), SUITES_MIN, SUITES_MAX)
workersCaben = max(0, min(WORKERS_MAX - agentes, floor((memLibreGb - SUITE_GB) / AGENTE_GB)))
memLibreGb   = min(box limit - used by the box, host MemAvailable)
```

`suitesCaben` is how many test suites fit, `workersCaben` how many more workers fit, `agentes` the live agents.
Example from the report: 13 GB and 7 agents -> (13 - 4.2 - 1) / 4 = 1.95 -> 1 suite at a time.

## Errors and exit codes

| Code | Exit | Meaning | What the caller does |
|---|---|---|---|
| `error_interno` | 1 | Unexpected failure (docker, git, orca, timeout) | Report `mensaje`; do not retry in a loop |
| `operacion_invalida` | 2 | Bad arguments, node verb without `--node` outside a node, unsafe prune | Fix the call |
| `nodo_inalcanzable` | 3 | ssh to the node failed (exit 255) | Retry once (flaky network); then report it |
| `capacidad_insuficiente` | 4 | No node can take another worker | Do not launch; wait |
| `worker_no_existe` | 5 | Unknown worktree/worker | Check `worker list` |
| `caja_ocupada` | 6 | There are live agents and the operation would kill them | Wait for 0; `--force` only with the operator's OK |
| `cuota_excedida` | 7 | Reserved: suite queue expired (gate-lock exits 75 for compatibility) | Retry later |
| `permiso` | 8 | Node verb without root | Run with `sudo` |
| `nodo_desconocido` | 9 | `--node` is not in nodos.json | Check nodos.json |
| `dependencia_faltante` | 10 | docker/orca/ssh/agent-box-egress missing | Install (install.sh) |
| `repo_no_registrado` | 11 | The repo is not in the node's orcad (Orca daemon) | Register the repo in Orca for that environment |
| `config_invalida` | 12 | box.env or nodos.json missing or incomplete | Fix the config |
| `worker_activo` | 13 | The worktree has live agents | Wait, or `--force` with OK |
| `worker_sucio` | 14 | The worktree has uncommitted or unpushed work | `boxctl salvage --apply` and retry; `--force` with OK |

`gate-lock.sh` (inside the box): exit code of the wrapped command; 75 if the wait expires; 2 if the
limit is invalid.

## GC and salvage: rules

- **Protected** (never killed, nor anything under them): PID 1, `claude`, `codex`, `docker-init`/`tini`,
  `sleep`, `sshd` and orcad (`.orca-remote/`).
- **Orphan** (`huerfano`): hangs from PID 1 with nothing protected above it, its comm is in the candidate list
  (node, jest, npm, mongod, chrome, dotnet, ...), it is older than `GC_HUERFANO_MIN`, and its cwd is NOT inside
  the worktree of a live claude (this respects `npm run dev &`). Anything started with `docker exec` (ppid 0) is
  a live session, not an orphan.
- **Suite**: the topmost process matching jest/vitest/`dotnet test`/`npm test`. It is cut (with its whole
  subtree) if it exceeds `SUITE_MAX_MIN` or if the subtree's RSS exceeds `SUITE_MAX_GB`.
- **Memory**: at the box's `MEM_ALERTA_PCT`, it alerts (journal, audit log, `ALERTA_CMD`); at `MEM_CORTE_PCT`,
  it cuts the largest live suite (one per watchdog pass, every 30 s). The same cause alerts once every
  `ALERTA_REPETIR_MIN` (30); going from alert to cut is a different cause and alerts immediately.
- **Slimming**: in idle worktrees (and the box clones, never a main clone) it deletes what can be regenerated
  (`node_modules`, `bin`/`obj` next to a .NET project, `dist`, `build`, `.next`, package caches under `.caja/`).
  An idle worktree weighs about 1 GB and almost all of it is that, so it frees space without requiring the work
  to be published. It requires git to ignore it and nothing versioned inside. Idle = `GC_CACHE_DIAS` days
  without moving HEAD, touching files or installing; with the disk at `GC_DISCO_PCT` (80) or more, one day.
  It does not touch a worktree with a process inside, mounted in a running container, or lending its
  dependencies through a symlink; if it cannot tell whether it is in use, it does not delete. It leaves
  `.caja/adelgazado`: boxd asks for `prepare` (`sin_dependencias`, missing dependencies) before the next gate.
- A worktree that cannot be pruned ends up in `fallos` (failures) and the cleanup continues with the rest.
- Killing = `kill -TERM` to the subtree, 5 s, `kill -KILL`. Every kill is recorded in the audit log; in dry
  run, the plan.
- **salvage**: for each dirty worktree it builds a commit with a temporary index (`read-tree HEAD` + `add -A` +
  `write-tree` + `commit-tree -p HEAD`), without moving HEAD or touching the agent's index or files, leaves it in
  `refs/wip/<branch>/<ts>` and pushes it to that same ref from inside the box (that is where the credentials are).
  The ref carries a timestamp so that force is never needed. All of that git runs inside the box
  (`docker exec -u agent`), never on the host: the agent writes the workspace repos and their config can execute
  anything. With the box off, `salvage`, `clean` and `gc` return `sinDatos: true` (no data, with `motivo`, the
  reason) and empty lists, and `prune` fails with `dependencia_faltante`; dirty work stays in the bind mount and
  survives the restart. If the push fails, the local ref remains. To recover: `git checkout -b rescue refs/wip/<branch>/<ts>`.

## `boxd` heartbeat contract (consumed by the notifications plugin)

`sudo boxd --json heartbeat` on a node (without `--wi`) returns the usual envelope
(`{"contrato": 1, "ok": true, "operacion": "latido", "datos": {...}}`). Same stability rules as above:
fields in this section are **added**, no existing one changes, and all the new ones are `omitempty`
(if they are absent, there is nothing to report). `boxd --json version` includes `capacidades` (capabilities:
`["preflight","fallo","capacidad","cola","enfriar","quemar","harness","quieta"]`): an old binary does not
have it, and the consumer can degrade without guessing.

```json
{"contrato": 1, "ok": true, "operacion": "latido", "datos": {
  "preflight": { "...": "as before (last node preflight)" },
  "capacidad": {"memTotalMb": 15939, "memDisponibleMb": 9693, "reservadoMb": 1800,
                "gatesCorriendo": 1, "cola": 1,
                "libresMb": 6869, "margenMb": 1024, "slots": 6, "fuente": "meminfo"},
  "cajas": [{
    "id": "12399", "fase": "trabajando", "worktree": "...", "actividad": {"...": "as before"},
    "fallo": {"gate": "test", "corrida": "publicar", "causa": "memoria",
              "diagnostico": "Se quedó sin memoria dos veces: el gate pide 7,5 GB y el nodo tiene 4,1 libres",
              "salida": "<= 60 lines, credentials masked", "exit": 137, "duracionMs": 412000,
              "picoMb": 5120, "ts": "2026-11-19T20:10:00-03:00", "reintentos": 1,
              "pedidoMb": 7680, "tests": ["Suite › test"], "escalado": true},
    "enfriada": true, "enfriadaDesde": "2026-11-19T19:40:00-03:00",
    "cola": {"posicion": 2, "motivo": "memoria: pide 4,9 GB y hay 2,0 GB libres",
             "desde": "2026-11-19T20:12:00-03:00", "gate": "test"},
    "quemada": true, "quemadaTs": "2026-11-19T21:00:00-03:00",
    "quemaBloqueada": {"codigo": "cambios_sin_publicar", "motivo": "hay 2 archivos sin commitear ...",
                       "ts": "2026-11-19T21:00:00-03:00"}
  }]
}}
```

| Field | Type | Meaning |
|---|---|---|
| `datos.capacidad.memTotalMb` | int | Physical RAM of the host (`MemTotal`). On a machine without `/proc/meminfo`, the `budget-mb`. |
| `datos.capacidad.memDisponibleMb` | int | Host `MemAvailable` right now. |
| `datos.capacidad.reservadoMb` | int | What running gates asked for and do not use yet. |
| `datos.capacidad.gatesCorriendo` | int | Gates currently admitted on the node. |
| `datos.capacidad.cola` | int | Gates waiting for room on the node. |
| `datos.capacidad.libresMb`, `margenMb`, `slots`, `fuente` | int, int, int, string | What a new gate can ask for now (`available - margin - reserved`), the margin, the cap on concurrent gates and where the memory figure comes from (`meminfo` or `presupuesto`, budget). |
| `cajas[].fallo` | object or absent | The box's last red gate (failure). Cleared when that gate passes. |
| `fallo.gate` | string | Gate name (`setup:N` for the setup step of `prepare`). |
| `fallo.causa` | string | Cause: `memoria` (memory), `red` (network), `timeout`, `credencial` (credential), `codigo` (code) or `desconocida` (unknown). |
| `fallo.diagnostico` | string | One line, in Spanish, for a person. A gate that died from memory starts with `oom (gate X, techo Y MB)` (`techo`: ceiling). |
| `fallo.salida` | string | Last 60 lines of output, with credentials masked (URL with a user, JWT, `key=value`, `Bearer`, long strings without `/`). |
| `fallo.exit` | int | Exit code of the last attempt (-1 if it could not be run; 1 if there was no memory in the queue). |
| `fallo.duracionMs`, `fallo.picoMb` | int | Duration of the last attempt and peak box memory in it: the gate's `memory.peak` if it could be isolated, otherwise the sampling without the inactive file cache (`picoMb` absent if it could not be measured). |
| `fallo.corrida` | string | `paso` (step), `publicar` (publish) or `preparar` (prepare). A red `step` can be intentional (red before green per AC): for notifications, look mainly at `publish` and `prepare`, or a `step` with an infrastructure cause. |
| `fallo.ts` | string RFC 3339 | When the failure was recorded. |
| `fallo.reintentos` | int | 0 or 1: how many times boxd re-ran it on its own (only `memoria` and `red`; never `timeout`). |
| `fallo.pedidoMb`, `fallo.tests` | int, string[] | Memory given to the gate; red tests if the output is from jest, vitest, dotnet test, playwright or go test. |
| `fallo.escalado` | bool | It will not fix itself (escalated): code, credential, unknown, timeout, memory or network twice, or memory that could not be retried (the ceiling cannot go up, the box did not start, the gate never ran). **This is the signal to notify.** It does not change `fase` (phase). |
| `cajas[].enfriada`, `enfriadaDesde` | bool, string | The box was stopped for inactivity (cooled); the worktree remains. Any verb starts it. |
| `cajas[].cola` | object or absent | The box's gate is waiting for room: `posicion` (1 = next), `motivo` (`memoria: ...`, `cpu: ...`, `turno: ...`), `desde` (since), `gate`. Read from the live tickets, not from the file. |
| `cajas[].quemada`, `quemadaTs` | bool, string | The box was burned: this WI is a tombstone (`id`, `fase`, `pr`, events) and nothing of it remains on the node. |
| `cajas[].modelo` | `clon` \| `viejo` | `clon`: the box mounts only its clone and delivers by bundle. `viejo` (old): it was created on a `git worktree` and has the clone's `.git` mounted writable; convert it with `boxd migrate`. A state without the field is reported as `viejo`. |
| `cajas[].remoto` | string or absent | https URL of the repo `publish` pushes to. It comes from the harness or from `box create --remote` and is validated against the tracker; never from the clone. |
| `cajas[].migracionRota` | object or absent | `migrate` failed and could not undo everything: `detalle`, `ts`. Must be notified: `publish` refuses until `boxd migrate --resolved`. |
| `cajas[].corrida.sha` | string or absent | The commit `publish` pinned in that run; `reconcile` only accepts a PR that shows it. |
| `cajas[].clon` | string or absent | Old model only: the `.git` of the clone the worktree hangs from, registered by the operator. |
| `cajas[].quietaDias` | int or absent | Only in `list`: days without real activity of an unfinished box, once it passes `--idle-days` (7). Informational; boxd deletes nothing because of it. |
| `cajas[].quemaBloqueada` | object or absent | A closed box that was not burned because something is unpublished: `codigo` (`cambios_sin_publicar`, `rama_sin_publicar`, `git`: unpublished changes, unpublished branch, git), `motivo`, `ts`. Must be notified: it is work that only exists on the node. |

`boxd --json burn` (dry run or `--apply`) returns the plan: `contenedor`, `worktree`, `clon`,
`rama`, `restos` (leftovers it deletes: today only `_capturas/<id>`), `restosNoReconocidos` (workspace
entries with the id in their name that boxd did not create: **they are never deleted**, they are listed so a
person decides), `verificado`, `bloqueo`, `aplicado`, `errores`.

The same data comes per box from `boxd --json heartbeat --wi ID` (the WI directly under `datos`) and from
`list` (`capacidad` under `datos.nodo` with `--metrics`).
