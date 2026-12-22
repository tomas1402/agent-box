# El harness: gates, reglas y trackers

El harness es el archivo JSON que le dice a `boxd` qué tiene que correr y qué tiene que exigir para
dejar salir un cambio de un repo. Va **fuera** del repo que se está cambiando, para que el agente no
lo pueda editar. `boxd` lo copia al admitir el work item; si lo cambiás después, volvé a correr
`caja alta`.

Ejemplos completos: [`harness.node.json`](../examples/harness.node.json) y
[`harness.node-mongo.json`](../examples/harness.node-mongo.json).

## Claves

El harness es JSON sin comentarios. Cada gate necesita `name` y `cmd`. Con un `tracker` que no sea
`ninguno`, `publicar` exige además `prTarget` y `tracker.repo` (`tracker_incompleto` si faltan). El
resto es opcional.

| Clave | Qué es |
|---|---|
| `setup[]` | Comandos que `boxd preparar` corre adentro de la caja (instalar dependencias, calentar caches) |
| `gates[]` | `{name, cmd, hard, timeoutSec, memMb}`. Solo los `hard` deciden la salida. `timeoutSec` por defecto: 1800. Sin `memMb`, `boxd` pide el pico de la última corrida verde más un 30 % |
| `urgente` | `{gates, repro, excluir}`: los gates cortos del [carril urgente](reloj.md#carril-urgente). Sin esta clave, `--urgente` se niega |
| `e2e.artifact` | Reporte JSON (Playwright o jest) que el gate de e2e escribe en cada corrida. Es la evidencia |
| `reglas.testsConCodigo` | La rama que toca código toca tests o e2e |
| `reglas.veredicto` | Revisión de alguien que no es el autor, sobre el commit exacto |
| `reglas.planE2E` | Plan de e2e por AC, rojo antes de verde y tabla en el ticket (ver abajo) |
| `reglas.informe` | Nota de revisión, un archivo por AC en `.caja/evidencia/` y el tablero `.caja/informe.html` |
| `feature`, `orden` | Opcionales. El mismo `feature` junta varios work items en un informe, ordenados por `orden` |
| `stack.compose` | Archivo de compose del stack local, relativo al repo |
| `stack.servicios[]` | Los únicos nombres de servicio que un journey puede poner en su `stack` |
| `stack.destinos[]` | URLs a las que pegan los gates; todas tienen que ser locales |
| `carga.reporte` | Dónde deja el gate de carga su reporte resumen |
| `carga.defaults` | `{p95Ms, errorPct, tenants, registros}`: pisa los umbrales de `boxd` para este repo |
| `prTarget` | Rama destino del PR |
| `branchPrefix`, `prTitlePrefix` | Prefijo de la rama y del título del PR |
| `tracker` | `{provider, repo, orgUrl, project}` (ver abajo) |

`e2e.artifact` queda sin commitear en el worktree: agregalo a tu `.gitignore`. El mismo `feature` en
varios work items arma un solo tablero, en el orden de `orden`.

## Reglas

Además de los gates hay reglas de proceso, que se prenden en el harness
(`"reglas"`) y que el agente no puede saltear, porque las chequea `boxd` antes de correr nada:

| Regla | Qué exige | Si no se cumple |
|---|---|---|
| `testsConCodigo` | Una rama que cambia código cambia también tests o e2e. Si el commit está en `prTarget`, se mide desde el commit del alta | `sin_tests` |
| `veredicto` | Alguien que no es el autor aprobó exactamente este commit. Si git dice el autor, `--quien` no puede ser ese nombre ni ese mail | `sin_veredicto`, `veredicto_viejo`, `veredicto_autor` |
| `informe` | Además: nota de la revisión, un archivo por AC en `.caja/evidencia/` (captura si el stack tiene front, web, ui, browser, pantalla o cliente) y `.caja/informe.html` escrito por boxd | `veredicto_sin_nota`, `informe_sin_plan`, `informe_sin_evidencia` |
| `planE2E` | Un plan de e2e con un journey por AC, validado por `boxd` y aprobado por un revisor; cada AC falló en algún `paso` antes de pasar | `plan_sin_validar`, `plan_sin_veredicto`, `plan_cambiado`, `sin_rojo_inicial`, `ac_sin_verde` |
| (con un journey de carga) | Un reporte de carga de esta corrida que cumple los umbrales y el volumen del plan | `carga_sin_reporte`, `carga_vieja`, `carga_umbral` |
| (siempre) | El e2e dejó su reporte en esta corrida, sin tests rojos ni salteados | `e2e_ausente`, `e2e_viejo`, `e2e_rojo` |
| (siempre) | La caja no tiene credenciales | `credencial_en_la_caja` |
| (siempre) | Tres fallos seguidos en el mismo gate frenan hasta que una persona destraba. Un informe incompleto no suma | `escalado` |

La revisión la anota quien revisa, desde afuera de la caja, y vale para un commit:

```bash
boxd veredicto --wi 123 --aprueba --quien "ana"
boxd veredicto --wi 123 --rechaza --quien "ana" --nota "falta el caso de lista vacía"
```

En el [carril urgente](reloj.md#carril-urgente) solo rigen `testsConCodigo` y `veredicto`, y el
veredicto se pide antes de sacar el PR de borrador, no antes de abrirlo.

## Plan de e2e por criterio de aceptación

Con `"reglas": {"planE2E": true}` el recorrido de un work item suma una fase, **refinar**, entre
`preparar` y el código:

1. **Los criterios los pasa el host, no la caja.** Un archivo fuera del repo con
   `{"acs": ["AC1: ...", "AC2: ..."], "carga": {"p95Ms": 500}}` y
   `boxd refinar --wi 123 --acs criterios.json`. `carga` es opcional y pisa los umbrales para esa US.
2. **La caja escribe el plan** en `.caja/e2e-plan.json`: un journey por AC, titulado `AC<n>: ...`,
   con `clase` (`funcional`, `compuesta` o `carga`), `stack`, `datos` (fixtures, volumen, tenants)
   y, para carga, `umbrales`.
3. **`boxd plan validar --wi 123`** chequea la forma: cada AC tiene un journey y uno solo, ninguno
   de otro criterio, todos con stack y datos, los compuestos con dos servicios o más y el stack
   local. Después **otro agente** lo revisa contra los AC y lo anota con
   `boxd plan veredicto --wi 123 --aprueba --quien agente-revisor`. La aprobación vale para ese
   archivo: si cambia, hay que revisarlo de nuevo.
4. **E2E en rojo, después código.** Cada `boxd paso` lee el reporte e2e (jest o Playwright) y anota
   por AC si falló o pasó; el AC sale del título del test (`AC2: ...`).
5. **Publicar** exige rojo inicial y verde final por AC, adjunta el reporte al work item y comenta la
   tabla.

Los umbrales de carga, de menor a mayor prioridad: los de `boxd` (p95 menor a 1000 ms, 0% de
errores, 3 tenants por 100.000 registros), `carga.defaults` del harness y `carga` del archivo de
`refinar`. `boxd` no levanta el stack ni corre k6: lo hace el gate del harness; `boxd` valida el
reporte resumen (`{"p95Ms", "errorPct", "throughput", "tenants", "registros"}`, o el
`--summary-export` de k6 con `tenants` y `registros` en la raíz). El diseño completo está en
[`reloj.md`](reloj.md#evidencia-e2e-por-criterio-de-aceptacion).

## Trackers

`tracker.provider` en el harness elige la integración. `boxd` no guarda credenciales: usa la CLI
del proveedor, que es la que tiene tu sesión.

| `provider` | CLI | Work item | Notas |
|---|---|---|---|
| `github` | `gh` | Un issue de `tracker.repo` (`dueño/repo`) | El PR referencia el issue |
| `azure` | `az` | Un work item de Azure Boards | `orgUrl` y `project` opcionales; el PR queda linkeado; con `orgUrl`, el reporte e2e se adjunta al WI |
| `ninguno` | — | — | Los gates deciden; no se comenta ni se abre nada |

Sumar otro (GitLab, Jira) es implementar la interfaz `Proveedor` de
[`boxd/internal/reloj/proveedor.go`](../boxd/internal/reloj/proveedor.go): tres funciones que arman comandos.

## Gates que no castigan la deuda vieja

En un repo real, el lint y los tests ya vienen con cosas rotas. Dos herramientas que se montan en
la caja (`--herramientas caja/herramientas`) resuelven eso sin aflojar el control:

- [`lint-diff.js`](../caja/herramientas/lint-diff.js): falla solo por errores en líneas que la rama agregó o cambió.
- [`jest-nuevos.js`](../caja/herramientas/jest-nuevos.js): si un test falla, lo corre también sobre la
  rama base. Lo que ya fallaba ahí se informa; lo que rompió la rama, frena.
