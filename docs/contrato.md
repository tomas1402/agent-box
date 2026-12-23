# Contrato de `boxctl` (v1)

`boxctl` es la interfaz canonica de la box de agentes. El MCP, el plugin, las skills y los
scripts del capataz son envoltorios: no tienen logica propia, llaman a `boxctl --json` y deciden
por `ok` y `error.codigo`. Esquema formal: [`contrato.schema.json`](contrato.schema.json).

## Reglas de estabilidad

- `contrato` es un entero. Agregar campos o verbos **no** lo sube; quitar o cambiar el significado
  de un campo, codigo o exit code **si** (y convive un ciclo con el anterior).
- Los codigos de error y sus exit codes no se renumeran: solo se agregan al final.
- Con `--json` hay exactamente un objeto JSON en stdout, tambien ante errores de argumentos o
  excepciones inesperadas. stderr queda para humanos.
- Las operaciones que cambian algo dejan una linea en `/var/log/agent-box.jsonl` del nodo
  (`ts, op, resultado, quien, ...`). Nunca secretos.

## Sobre

```json
{"contrato": 1, "ok": true,  "operacion": "estado", "datos": { ... }}
{"contrato": 1, "ok": false, "operacion": "caja-reiniciar",
 "error": {"codigo": "caja_ocupada", "mensaje": "hay 6 agentes vivos ...", "detalle": {"agentes": 6}}}
```

## Donde corre cada verbo

| Dominio | Verbos | Donde | Por que |
|---|---|---|---|
| Nodo | `estado`, `suites`, `limpiar`, `podar`, `caja-reiniciar`, `mantenimiento`, `logs`, `firewall`, `gc`, `salvar` | En el nodo, como root (`sudo`). Desde la Mac: `--nodo X` los reenvia por `ssh <alias> sudo boxctl --json ...` | Necesitan docker, `/proc` y el workspace del host |
| Pool | `nodos`, `worker lista`, `worker alta`, `worker baja` | En la Mac | `orca` (worktrees, repos, agentes) existe solo ahi |
| Ambos | `version` | Donde sea | |

Excepcion: `limpiar --aplicar` desde la Mac borra los worktrees que Orca conoce con
`orca worktree rm` y el resto con `podar` remoto. En el nodo, `limpiar --aplicar` saltea los de
Orca (`salteados[].motivo = gestionado-por-orca`) para no desincronizarlo.

## Operaciones

| Operacion | Cambia algo | Datos (resumen) | Errores tipicos |
|---|---|---|---|
| `version` | no | `version`, `contrato` | |
| `estado` | no | `alertas[{nivel, que: memoria-caja\|swap-host\|zombies\|disco\|deriva\|agentes-detenidos, valor}], nodo, ts, host{carga[3], nproc, totalGb, disponibleGb, swapUsadoGb, discoPct}, caja{estado, runtime, init, memGb, cpus, memUsadaGb, zombies, creada} \| null, capacidad{suitesCaben, workersCaben, agentes, memCajaGb, memLibreGb}, suites{ocupadas}, deriva[{campo, esperado, actual}]` | `config_invalida`, `permiso` |
| `suites` | no | `slots, ocupados[{slot, pid}], libres, agentes` | |
| `limpiar [--aplicar]` | con `--aplicar` | `worktrees[{path, balde, tipo, rama, sucios, sinPush, inactivoDias, orca}], podables[], aplicado, podados[], salteados[]` | |
| `podar <path>` | si | `podado{...}` | `worker_no_existe`, `operacion_invalida` (balde no seguro o fuera del workspace) |
| `caja-reiniciar [--forzar]` | si | `recreada, agentesMatados, deriva[], salvados[]` (corre `salvar --aplicar` antes; si falla, frena salvo `--forzar`) | `caja_ocupada` (hay agentes y no hay `--forzar`) |
| `mantenimiento` | si | `discoPct, podables, cajasHuerfanas[{nombre, hace}]` | |
| `logs [-n N]` | no | `lineas[]` (objetos de la bitacora) | |
| `firewall estado\|aplicar\|confirmar\|quitar\|verificar\|refrescar [--deadman S]` | si (menos estado/verificar) | `accion, salida[]` | `dependencia_faltante`, `error_interno` (verificacion fallida) |
| `gc [--alcance memoria\|procesos\|disco\|todo] [--aplicar]` | con `--aplicar` | `alcance, aplicado, procesos?{memPct, alerta, acciones[{tipo: huerfano\|suite-tiempo\|suite-ram\|memoria-alta, pid, pids[], comm, args, rssMb, edadMin, motivo}]}, tmp?[], caches?[], adelgazados?{dias, aplicado, mb, recientes, ocupados[], fallos[{path, motivo}], worktrees[{path, mb, quietoDias, dirs}]}, worktrees?{podables, podados, salteados, fallos}` | |
| `adelgazar [--dias N] [--aplicar] [--raiz DIR ...]` | con `--aplicar` | lo mismo que `gc.adelgazados` | Con `--raiz` corre en esta maquina, sin ser nodo |
| `salvar [--aplicar]` | con `--aplicar` | `aplicado, ts, salvados[{path, rama, ref, commit?, pusheado, errorPush?}], fallos[], limpios` | |
| `nodos` | no | `nodos[{nombre, habilitado, orcaEnvironment, alcanzable, estado \| error}]` | `config_invalida` (falta nodos.json) |
| `worker lista` | no | `workers[{nodo, id, path, rama, repo, nombre, estado, host, terminales, actividad, seguimiento, agentes[]}]` | `dependencia_faltante` (sin orca) |
| `panel [--servir] [--puerto 4319] [--estado-dir DIR]` | no | `ts, sesiones[] (con terminal), abiertos[] (sin terminal), reloj[{id, fase, etapa, detalle, desde, ultimoCambio, archivos{codigo,tests,e2e,docs}, corrida{tipo, codigo, inicio, ms, gates[{nombre, verde, ms}]} \| null, fallosSeguidos, repo, ultimoGate, esperando[], huecos[], sesion?}], avisos[]`. Cada fila de sesión: `repo, nombre, rama, estado, host, terminales, actividad, seguimiento, caja{wi, fase, etapa} \| null` (se junta con el reloj por el path del worktree). `etapa` = `sin-cambios \| codigo \| tests \| e2e \| docs \| gates \| publicando \| inactiva`; la escribe boxd, no el agente. Además `cajas[]` (el estado completo de boxd por caja, de la Mac y de cada nodo, con `nodo`, `titulo`, `rama`, `eventos[]` y `metricas{viva, memMb, techoMb, cpuPct}`) y `nodos[{nombre, alcanzable, vivas, techosMb, presupuestoMb, error?}]`. Los nodos se leen por ssh en un hilo de fondo (cada 15 s): el panel no espera a ninguno. Además `prs[{provider, orgUrl, project, repo, ok (true \| false \| null mientras lee), error, prs[{id, titulo, url, origen, destino, borrador, aprobaciones, pidenCambios, estado (esperando \| aprobado \| cambios \| borrador), wi[]}]}]`: los PR abiertos de cada repo que aparece en los trackers, leídos con `az repos pr list` / `gh pr list` en un hilo de fondo (cada 60 s, solo lectura). Cada caja suma `pr{id, url, estado} \| null` y `prEstado` (`abierto \| cerrado \| desconocido`), juntados por rama == rama origen | |
| `aprobar --wi ID [--wi ID...] \| --shipeables [--aplicar]` | con `--aplicar` | `aplicar, resultado[{wi, titulo, veredicto, ok, aplicado, comando? \| pr? \| error?}]`. Vota aprobado en el PR (con `az` o `gh` de esta maquina) solo si el veredicto de shipeo lo permite; no mergea. Cada voto queda en `~/.local/share/agent-box/aprobaciones.jsonl` | `operacion_invalida` (ninguna caja por aprobar coincide) |
| `deploy [--seguir [--cada S] [--notificar]] [--aplicar]` | con `--aplicar` | `aplicar, cajas[{wi, titulo, etapa, tono, texto, tarjeta{campo, valor, estado, aviso?, sinConfigurar?}, propuesta{campo, de, a} \| null, shipeo, mover?}], movidas[], argo[]`. Sigue cada caja publicada: PR, imagen en el repo de infra, app de Argo y el ambiente de la tarjeta (`despliegue.json`). Con `--aplicar` adelanta el ambiente de la tarjeta | |
| `worker alta --repo R --rama B [--wi ID] [--base origin/main] [--aplicar]` (`--nodo auto\|X`) | con `--aplicar` | `nodo, environment, repo, rama, base, wi, capacidad, aplicado, worktree?{id, path, rama}` | `capacidad_insuficiente`, `repo_no_registrado`, `nodo_inalcanzable` |
| `worker baja --worktree ID\|PATH --nodo X [--aplicar] [--forzar]` | con `--aplicar` | `nodo, worktree, balde, aplicado` | `worker_no_existe`, `worker_activo`, `worker_sucio` |

## Capacidad (una sola formula)

Implementada en `boxctl.capacidad()` y replicada en `caja/gate-lock.sh`; un test verifica que den
lo mismo. Parametros en `box.env` (`AGENTE_GB`, `SUITE_GB`, `RESERVA_GB`, `SUITES_MIN/MAX`,
`WORKERS_MAX`).

```
suitesCaben  = clamp(floor((MEM_GB - agentes*AGENTE_GB - RESERVA_GB) / SUITE_GB), SUITES_MIN, SUITES_MAX)
workersCaben = max(0, min(WORKERS_MAX - agentes, floor((memLibreGb - SUITE_GB) / AGENTE_GB)))
memLibreGb   = min(limite de la caja - usada por la caja, MemAvailable del host)
```

Ejemplo del informe: 13 GB y 7 agentes -> (13 - 4,2 - 1) / 4 = 1,95 -> 1 suite a la vez.

## Errores y exit codes

| Codigo | Exit | Significa | Que hace el que llama |
|---|---|---|---|
| `error_interno` | 1 | Fallo inesperado (docker, git, orca, timeout) | Reportar `mensaje`; no reintentar en loop |
| `operacion_invalida` | 2 | Argumentos mal, verbo de nodo sin `--nodo` fuera de un nodo, poda no segura | Corregir la llamada |
| `nodo_inalcanzable` | 3 | ssh al nodo fallo (exit 255) | Reintentar una vez (red inestable); despues avisar |
| `capacidad_insuficiente` | 4 | Ningun nodo admite otro worker | No lanzar; esperar |
| `worker_no_existe` | 5 | Worktree/worker desconocido | Revisar `worker lista` |
| `caja_ocupada` | 6 | Hay agentes vivos y la operacion los mataria | Esperar a 0; `--forzar` solo con OK de quien opera |
| `cuota_excedida` | 7 | Reservado: cola de suites vencida (gate-lock sale 75 por compatibilidad) | Reintentar mas tarde |
| `permiso` | 8 | Verbo de nodo sin root | Correr con `sudo` |
| `nodo_desconocido` | 9 | `--nodo` no esta en nodos.json | Revisar nodos.json |
| `dependencia_faltante` | 10 | Falta docker/orca/ssh/agent-box-egress | Instalar (install.sh) |
| `repo_no_registrado` | 11 | El repo no esta en el orcad del nodo | Registrar el repo en Orca para ese environment |
| `config_invalida` | 12 | Falta o esta incompleto box.env o nodos.json | Corregir config |
| `worker_activo` | 13 | El worktree tiene agentes vivos | Esperar o `--forzar` con OK |
| `worker_sucio` | 14 | El worktree tiene trabajo sin commitear o sin pushear | `boxctl salvar --aplicar` y reintentar; `--forzar` con OK |

`gate-lock.sh` (adentro de la caja): exit del comando envuelto; 75 si vence la espera; 2 si el
tope es invalido.

## GC y salvar: reglas

- **Protegidos** (nunca se matan, ni lo que cuelga de ellos): PID 1, `claude`, `codex`, `docker-init`/`tini`,
  `sleep`, `sshd` y el orcad (`.orca-remote/`).
- **Huerfano**: cuelga de PID 1 sin protegido arriba, comm de la lista de candidatos (node, jest, npm,
  mongod, chrome, dotnet, ...), mas viejo que `GC_HUERFANO_MIN`, y su cwd NO esta dentro del worktree de un
  claude vivo (respeta `npm run dev &`). Lo lanzado por `docker exec` (ppid 0) es una sesion viva, no huerfano.
- **Suite**: el proceso de mas arriba que matchea jest/vitest/`dotnet test`/`npm test`. Se corta (con todo
  su subarbol) si pasa `SUITE_MAX_MIN` o si el RSS del subarbol pasa `SUITE_MAX_GB`.
- **Memoria**: al `MEM_ALERTA_PCT` de la caja, alerta (journal, bitacora, `ALERTA_CMD`); al `MEM_CORTE_PCT`,
  corta la suite viva mas grande (una por pasada del vigia, cada 30 s). La misma causa avisa una vez cada
  `ALERTA_REPETIR_MIN` (30); pasar de la alerta al corte es otra causa y avisa en el momento.
- **Adelgazar**: en los worktrees quietos (y los clones de las cajas, nunca un clon principal) borra lo que se regenera (`node_modules`, `bin`/`obj` al lado de un
  proyecto .NET, `dist`, `build`, `.next`, caches de paquetes de `.caja/`). Un worktree quieto pesa ~1 GB y casi
  todo es eso, asi que libera sin pedir que el trabajo este publicado. Exige que git lo ignore y que no haya
  nada versionado adentro. Quieto = `GC_CACHE_DIAS` sin mover HEAD, tocar archivos ni instalar; con el disco en
  `GC_DISCO_PCT` (80) o mas, un dia. No toca un worktree con un proceso adentro, montado en un contenedor que
  corre, o que presta sus dependencias por symlink; si no puede saber que esta en uso, no borra. Deja
  `.caja/adelgazado`: boxd pide `preparar` (`sin_dependencias`) antes del proximo gate.
- Un worktree que no se puede podar queda en `fallos` y la limpieza sigue con el resto.
- Matar = `kill -TERM` al subarbol, 5 s, `kill -KILL`. Cada kill queda en la bitacora; en dry-run, el plan.
- **salvar**: por cada worktree sucio arma un commit con un index temporal (`read-tree HEAD` + `add -A` +
  `write-tree` + `commit-tree -p HEAD`), sin mover HEAD ni tocar el index o los archivos del agente, lo deja en
  `refs/wip/<rama>/<ts>` y lo pushea a ese mismo ref desde adentro de la caja (ahi estan las credenciales).
  El ref lleva timestamp para no necesitar nunca force. Todo ese git corre adentro de la caja
  (`docker exec -u agent`), nunca en el host: los repos del workspace los escribe el agente y su config puede
  ejecutar cualquier cosa. Con la caja apagada `salvar`, `limpiar` y `gc` devuelven `sinDatos: true` (con
  `motivo`) y listas vacias, y `podar` falla con `dependencia_faltante`; lo sucio sigue en el bind-mount y
  sobrevive al reinicio. Si el push falla queda el ref local. Recuperar: `git checkout -b rescate refs/wip/<rama>/<ts>`.

## Contrato del latido de `boxd` (lo consume el plugin de avisos)

`sudo boxd --json latido` en un nodo (sin `--wi`) devuelve el sobre de siempre
(`{"contrato": 1, "ok": true, "operacion": "latido", "datos": {...}}`). Mismas reglas de
estabilidad que arriba: los campos de esta seccion se **agregan**, ninguno existente cambia, y
todos los nuevos son `omitempty` (si no estan, no hay nada que avisar). `boxd --json version`
trae `capacidades` (`["preflight","fallo","capacidad","cola","enfriar","quemar","harness","quieta","agentes"]`): un binario
viejo no la tiene y el consumidor puede degradar sin adivinar.

```json
{"contrato": 1, "ok": true, "operacion": "latido", "datos": {
  "preflight": { "...": "como antes (ultimo preflight del nodo)" },
  "capacidad": {"memTotalMb": 15939, "memDisponibleMb": 9693, "reservadoMb": 1800,
                "gatesCorriendo": 1, "cola": 1,
                "libresMb": 6869, "margenMb": 1024, "slots": 6, "fuente": "meminfo"},
  "cajas": [{
    "id": "12399", "fase": "trabajando", "worktree": "...", "actividad": {"...": "como antes"},
    "fallo": {"gate": "test", "corrida": "publicar", "causa": "memoria",
              "diagnostico": "Se quedó sin memoria dos veces: el gate pide 7,5 GB y el nodo tiene 4,1 libres",
              "salida": "<= 60 lineas, credenciales tapadas", "exit": 137, "duracionMs": 412000,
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

| Campo | Tipo | Significado |
|---|---|---|
| `datos.capacidad.memTotalMb` | int | RAM fisica del host (`MemTotal`). En una maquina sin `/proc/meminfo`, el `presupuesto-mb`. |
| `datos.capacidad.memDisponibleMb` | int | `MemAvailable` del host ahora. |
| `datos.capacidad.reservadoMb` | int | Lo que los gates que corren pidieron y todavia no usan. |
| `datos.capacidad.gatesCorriendo` | int | Gates admitidos ahora en el nodo. |
| `datos.capacidad.cola` | int | Gates esperando lugar en el nodo. |
| `datos.capacidad.libresMb`, `margenMb`, `slots`, `fuente` | int, int, int, string | Lo que un gate nuevo puede pedir ya (`disponible - margen - reservado`), el margen, el tope de gates a la vez y de donde sale la memoria (`meminfo` o `presupuesto`). |
| `cajas[].fallo` | objeto o ausente | El ultimo gate rojo de la caja. Se borra cuando ese gate pasa. |
| `fallo.gate` | string | Nombre del gate (`setup:N` para el setup de `preparar`). |
| `fallo.causa` | string | `memoria`, `red`, `timeout`, `credencial`, `codigo` o `desconocida`. |
| `fallo.diagnostico` | string | Una linea en castellano para una persona. Un gate que murio por memoria empieza con `oom (gate X, techo Y MB)`. |
| `fallo.salida` | string | Ultimas 60 lineas de la salida, con credenciales tapadas (URL con usuario, JWT, `clave=valor`, `Bearer`, cadenas largas sin `/`). |
| `fallo.exit` | int | Exit del ultimo intento (-1 si no se pudo correr; 1 si no hubo memoria en la cola). |
| `fallo.duracionMs`, `fallo.picoMb` | int | Duracion del ultimo intento y pico de memoria de la caja en ese intento: `memory.peak` del gate si se pudo aislar, si no el muestreo sin la cache de archivos inactiva (`picoMb` ausente si no se pudo medir). |
| `fallo.corrida` | string | `paso`, `publicar` o `preparar`. Un rojo de `paso` puede ser buscado (rojo antes de verde por AC): para avisar, mirar sobre todo `publicar` y `preparar`, o un `paso` con causa de infraestructura. |
| `fallo.ts` | string RFC 3339 | Cuando se cerro el fallo. |
| `fallo.reintentos` | int | 0 o 1: cuantas veces boxd lo volvio a correr solo (solo `memoria` y `red`; `timeout` nunca). |
| `fallo.pedidoMb`, `fallo.tests` | int, string[] | Memoria que se le dio al gate; tests rojos si la salida es de jest, vitest, dotnet test, playwright o go test. |
| `fallo.escalado` | bool | No se arregla solo: codigo, credencial, desconocida, timeout, memoria o red dos veces, o memoria que no se pudo reintentar (el techo no puede subir, la caja no arranco, el gate no llego a correr). **Es la señal para avisar.** No cambia `fase`. |
| `cajas[].enfriada`, `enfriadaDesde` | bool, string | La caja se paro por inactividad; el worktree sigue. Cualquier verbo la arranca. |
| `cajas[].cola` | objeto o ausente | El gate de la caja espera lugar: `posicion` (1 = la proxima), `motivo` (`memoria: ...`, `cpu: ...`, `turno: ...`), `desde`, `gate`. Se lee de los tickets vivos, no del archivo. |
| `cajas[].quemada`, `quemadaTs` | bool, string | La caja se quemo: este WI es una lapida (`id`, `fase`, `pr`, eventos) y en el nodo no queda nada de el. |
| `cajas[].modelo` | `clon` \| `viejo` | `clon`: la caja solo monta su clon y entrega por bundle. `viejo`: se dio de alta sobre un `git worktree` y tiene montado, con escritura, el `.git` del clon; se pasa con `boxd migrar`. Un estado sin el campo se informa como `viejo`. |
| `cajas[].remoto` | string o ausente | URL https del repo al que empuja `publicar`. Sale del harness o de `caja alta --remoto` y se valida contra el tracker; nunca del clon. |
| `cajas[].migracionRota` | objeto o ausente | `migrar` falló y no pudo deshacer todo: `detalle`, `ts`. Hay que avisar: `publicar` se niega hasta `boxd migrar --resuelta`. |
| `cajas[].corrida.sha` | string o ausente | El commit que `publicar` fijó en esa corrida; `conciliar` solo acepta un PR que lo muestre. |
| `cajas[].clon` | string o ausente | Solo modelo viejo: el `.git` del clon del que cuelga el worktree, registrado por el operador. |
| `cajas[].quietaDias` | int o ausente | Solo en `lista`: dias sin actividad real de una caja que no termino, cuando pasa `--quieta-dias` (7). Informa; boxd no borra nada por esto. |
| `cajas[].quemaBloqueada` | objeto o ausente | Una caja cerrada que no se quemo porque hay algo sin publicar: `codigo` (`cambios_sin_publicar`, `rama_sin_publicar`, `git`), `motivo`, `ts`. Hay que avisar: es trabajo que solo existe en el nodo. |

`boxd --json quemar` (ensayo o `--aplicar`) devuelve el plan: `contenedor`, `worktree`, `clon`,
`rama`, `restos` (lo que borra: hoy solo `_capturas/<id>`), `restosNoReconocidos` (entradas del
workspace con el id en el nombre que boxd no creo: **nunca se borran**, se listan para que una
persona decida), `verificado`, `bloqueo`, `aplicado`, `errores`.

Lo mismo sale por caja en `boxd --json latido --wi ID` (el WI directo en `datos`) y en
`lista` (`capacidad` en `datos.nodo` con `--metricas`).
