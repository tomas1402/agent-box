<p align="center">
  <img src="docs/assets/logo.svg" width="96" alt="agent-box">
</p>

<h1 align="center">agent-box</h1>

<p align="center">
  Una caja por tarea para tus agentes de código, y un reloj que no los deja decir "listo" sin pruebas.
</p>

> **Estado: alfa.** Su autor lo usa a diario para abrir PRs reales, pero la interfaz todavía
> cambia. Comandos, mensajes y documentación están en español.

[Empezar](#empezar-en-5-minutos) ·
[Primer work item](#tu-primer-work-item) ·
[Bugs urgentes](#un-bug-urgente) ·
[Con un agente](#usarlo-con-un-agente) ·
[Límites](#límites-conocidos) ·
[Documentación](#documentación)

## Qué problema resuelve

Si corrés agentes de código (Claude Code, Codex y similares) en serio, te encontrás con tres cosas:

- **El agente dice que terminó y no terminó.** Corrió los tests "más o menos", salteó el que
  fallaba o abrió el PR con el lint roto.
- **Varios agentes a la vez tumban la máquina.** Cada uno lanza su suite de tests y la RAM no alcanza.
- **El agente tiene tus credenciales.** Puede abrir el PR, comentar el ticket o pushear a donde quiera.

agent-box separa esas tres cosas del agente:

| | El agente, adentro de su caja | `boxd`, afuera |
|---|---|---|
| Editar código y correr tests | sí | no edita |
| Decidir que los gates pasaron | no | sí: los corre de nuevo él |
| Abrir el PR y comentar el ticket | no tiene credenciales | sí, y solo con los gates en verde |
| Subirse la RAM | no | sí, si el nodo tiene memoria libre; si no, el gate espera en una cola |

## Cómo funciona

```
 vos / un orquestador                       boxd (el reloj, en el host)
        │                                            │
        │  boxd caja alta --wi 123                   │  crea box-123 (Docker), sin credenciales
        ▼                                            │
 ┌─ box-123 ────────────────┐   boxd publicar        │  sube la RAM de la caja
 │ el agente edita y prueba │ ◄───────────────────── │  corre los gates ADENTRO: lint, tests, build, e2e
 │ su worktree, nada más    │                        │  exige la evidencia de e2e de esa corrida
 └──────────────────────────┘                        │  baja la RAM
                                                     ▼
                                  todo en cero → abre el PR y comenta el ticket
                                  algo en rojo → "frenado"; a los 3 fallos, "escalado"
```

- **Los gates salen de un archivo, no del agente.** `boxd` copia el [harness](docs/harness.md) al
  admitir el trabajo. El agente puede cambiar el repo, pero no lo que se corre para dejarlo salir.
- **El e2e tiene que dejar evidencia.** Un reporte de Playwright o de jest escrito en esa corrida.
  Un test salteado o inestable no cuenta como verde.
- **Las reglas las chequea un programa.** Tests con cada cambio de código, revisión de otro sobre el
  commit exacto y, si lo pedís, un e2e por criterio de aceptación que `boxd` haya visto fallar antes
  de pasar. Ver [las reglas](docs/harness.md#reglas).
- **Cada caja dice en qué está.** Código, tests, e2e, gates o PR: `boxd` lo deduce de los archivos
  que tocó la rama.
- **Se sabe cuánto trabajó cada caja.** `boxd tiempos` separa horas de caja, hora reloj y paralelismo;
  los ratos quietos no suman.
- **Lo que no se usa se libera.** Una caja quieta se apaga y queda el worktree; en un nodo se
  pueden borrar solas las dependencias y los compilados de los worktrees quietos (`GC_APLICAR`). Tu
  código no se toca.

### Palabras que usa este README

| Palabra | Qué es |
|---|---|
| Work item | El ticket (bug, historia) que se está resolviendo. Su número identifica a la caja: `box-123` |
| Worktree | El clon del repo, propio de esa tarea y en su rama de trabajo, que se monta en la caja |
| Gate | Un comando que tiene que salir con cero para que el cambio pueda salir: lint, tests, build, e2e |
| Harness | El archivo JSON con los gates y las reglas de un repo |
| Reloj | `boxd`: el programa que corre los gates desde afuera de la caja y decide la salida |
| Ensayo | Un `publicar` que corre todo y no escribe nada afuera. Es el modo por defecto |
| Nodo | Una máquina que corre cajas |

## Empezar en 5 minutos

Necesitás Docker andando, Go 1.22 o más nuevo, Python 3.9 o más nuevo y `make`.

```bash
git clone https://github.com/tomas1402/agent-box.git
cd agent-box
make demo
```

`make demo` compila `boxd`, crea una caja de verdad, corre un gate adentro y la borra. No toca ningún
repo tuyo ni ningún servicio externo; solo escribe en `bin/` y en `~/.cache/agent-box-demo`. Tarda
unos segundos, más la descarga de la imagen la primera vez. Deberías ver esto:

```
1. Se admite el work item 9001 y se crea su caja (imagen debian:bookworm-slim).
   caja creada: True
   techo de RAM mientras se edita: 1200 MB
   variables con credenciales adentro de la caja: 0
2. publicar corre los gates ADENTRO de la caja, con la RAM subida para la corrida.
   el gate vio: host=7f99c3a69140 techo=5368709120
   RAM subio: True, y volvio a bajar: True
   resultado: ensayo_verde (ensayo: los gates dieron cero y no se escribio en ningun lado)
   lo que habria corrido con --salida ejecutar: az repos pr create ...
   techo de RAM despues de la corrida: 1200 MB
3. Una caja con un token en su entorno no publica: el reloj la revisa antes de correr nada.
   resultado: credencial_en_la_caja, gates corridos: 0
4. Se borran las cajas.
```

`make ayuda` lista el resto: `demo-etapas` (la misma idea sin Docker), `panel`, `test`, `install`.

## Tu primer work item

Necesitás:

- Un clon del repo para esta tarea (`git clone`), parado en su rama de trabajo. Un `git worktree`
  también sirve: el alta lo pasa a clon propio, para no montarle a la caja el `.git` del principal.
- Una imagen de Docker con lo que tus gates usan. Para un proyecto Node, `node:22-bookworm`.
- La CLI de tu tracker con sesión iniciada: `gh` para GitHub, `az` para Azure DevOps.

**1. Escribí el harness de tu repo** y guardalo fuera del repo, para que el agente no lo pueda editar:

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

Todas las claves están en [`docs/harness.md`](docs/harness.md); hay ejemplos completos en
[`examples/`](examples/).

**2. Instalá y dejá tus opciones fijas.** `make install` copia `boxd` y `boxctl` a `~/.local/bin`.
Las opciones van en `~/.config/agent-box/boxd.conf`, una por línea:

```
docker=true
imagen=node:22-bookworm
runtime=runc
```

`runc` es el runtime común de Docker. Si tu host tiene [gVisor](https://gvisor.dev), usá `runsc`: aísla
más. Con gVisor en una red propia agregá `dns=1.1.1.1,9.9.9.9`, porque ahí el DNS de Docker no responde.

**3. Admití el work item y prepará su caja.**

```bash
boxd --aplicar caja alta --wi 123 --worktree /ruta/al/clon --config harness.json --titulo "Lo que pide el ticket"
boxd --aplicar preparar --wi 123      # corre el setup del harness adentro de la caja
```

El alta chequea antes, con lecturas, que tus credenciales de git y del tracker sirven hoy.

**4. Trabajá.** Vos o tu agente editan el worktree. Para ver cómo viene un gate sin publicar:

```bash
boxd paso --wi 123 --gate test
boxd estado --wi 123
boxd lista --observar --metricas
```

**5. Commiteá y pedí la revisión.** Con `reglas.veredicto`, la anota alguien que no es el autor y vale
para ese commit: `boxd veredicto --wi 123 --aprueba --quien "ana"`.

**6. Publicá.** Primero el ensayo, que corre todos los gates y no escribe nada afuera:

```bash
boxd --aplicar publicar --wi 123
```

```
  ok    lint                   exit 0        8 s
  ok    test                   exit 0      276 s
  ok    build                  exit 0       14 s
  ok    e2e                    exit 0       16 s

ensayo_verde: los gates dieron cero. No se escribió en el tracker. [...] Con --salida ejecutar se publica de verdad.
```

Y después la salida de verdad, que vuelve a correr los gates, pushea la rama, abre el PR y comenta el
work item. Nunca mergea:

```bash
boxd --aplicar --salida ejecutar publicar --wi 123 --descripcion pr.md
```

Si un gate falla, `boxd` muestra el final de su salida y el work item queda `frenado`. A los tres
fallos seguidos en el mismo gate queda `escalado` y hace falta `boxd destrabar`. Al terminar,
`boxd --aplicar caja baja --wi 123` borra la caja; el worktree queda.

`boxd ayuda` lista todos los verbos. Los que crean, borran o publican no hacen nada sin `--aplicar`:
muestran lo que harían. Con `--json` cualquier verbo devuelve el objeto completo.

### Sin work item, o varias cajas para el mismo

`--wi` es el nombre de la caja; el ticket sale del número con que empieza. `123-api` y `123-web`
cuelgan los dos del 123. Con un nombre sin número (`--wi arreglo-login`) no hay ticket: el PR sale
igual y el resultado de los gates queda en su descripción. `--ticket N` o `--ticket ninguno` lo
dicen a mano.

## Un bug urgente

La suite completa puede tardar más que el arreglo. El carril urgente corre pocos gates antes de abrir
el PR **en borrador**, y el resto con el PR ya abierto:

```bash
boxd --aplicar caja alta --wi 123 --urgente --worktree DIR --config harness.json --titulo "..."
boxd --aplicar preparar --wi 123
boxd paso --wi 123 --gate repro                            # el test que reproduce el bug: tiene que fallar
# ... arreglo y commit ...
boxd --aplicar --salida ejecutar publicar --wi 123 --urgente   # gates cortos, PR en borrador
# ... revisión de otro ...
boxd --aplicar --salida ejecutar publicar --wi 123             # todos los gates, saca el borrador
```

El harness tiene que declarar `urgente`. Si la rama toca archivos de autenticación,
permisos, pagos o migraciones, `boxd` se niega; lo decide por la ruta, así que la revisión sigue haciendo falta. Detalle y límites en [`docs/reloj.md`](docs/reloj.md#carril-urgente).

## Usarlo con un agente

El repo trae un plugin de Claude Code con la skill `usar-caja`, que le enseña al agente el recorrido
completo y qué hacer con cada respuesta de `boxd`:

```
/plugin marketplace add /ruta/a/agent-box
/plugin install agent-box@agent-box
```

Después alcanza con pedirle: "trabajá el 123 en una caja; el worktree está en X y el harness en Y".

## El tablero

`make panel` abre un tablero en `http://127.0.0.1:4319`: los PR abiertos de cada repo, una tarjeta por
caja en curso con lo que está haciendo y lo que falta, y para cada caja lista un veredicto
(`shipear`, `mirar`, `frena` o `incompleta`) con la evidencia que dejaron los tests. Lo único que
escribe es aprobar un PR, con dos clics tuyos; nunca mergea. Cómo decide:
[`docs/reloj.md`](docs/reloj.md#panel).

## Varias máquinas

`boxctl` opera uno o más hosts ("nodos") por ssh: salud, capacidad, limpieza de disco y de procesos
huérfanos, firewall de salida con lista de dominios permitidos y respaldo del trabajo sin commitear
antes de reiniciar. Asume un nodo Linux con systemd. Para instalar uno:
[`docs/despliegue.md`](docs/despliegue.md).

## Límites conocidos

- **No es una frontera de seguridad certificada.** Con `runc` el aislamiento es el de Docker. Leé
  [`SECURITY.md`](SECURITY.md) antes de darle a una caja acceso a algo que te importe.
- **El agente no se lanza solo.** agent-box crea la caja y controla la salida; cómo metés al agente
  adentro (ssh, `docker exec`, tu orquestador) queda de tu lado, igual que darle un token acotado.
- **Trackers: GitHub y Azure DevOps.** El de GitHub tiene tests de los comandos que arma, pero todavía
  no abrió un PR real. El adjunto del reporte e2e en Azure tampoco se probó contra un Azure real.
- **El borrador no es un candado en Azure.** Su documentación no dice que completar un PR en borrador
  esté bloqueado: el freno firme es una política de aprobación en la rama destino.
- **El veredicto del tablero, `boxctl aprobar` y el seguidor de deploy solo andan con Azure DevOps**, y
  el seguidor asume Argo CD y un repo de infra con commits `Update <x> image to <ref>:<build>`.
- **`boxd` ve que un test falló, no por qué.** Que el rojo inicial sea por el motivo correcto lo mira
  el revisor.

## Documentación

| Documento | Para qué |
|---|---|
| [`docs/harness.md`](docs/harness.md) | Escribir el harness: claves, reglas, plan de e2e, trackers, deuda vieja |
| [`docs/reloj.md`](docs/reloj.md) | Cómo decide `boxd`: verbos, estados, carril urgente, memoria, tablero |
| [`docs/despliegue.md`](docs/despliegue.md) | Instalar o actualizar un nodo Linux |
| [`docs/contrato.md`](docs/contrato.md) | El JSON de `boxctl` y del latido de `boxd`, para integrarlos |
| [`docs/libreria-e2e.md`](docs/libreria-e2e.md) | El catálogo de viajes e2e (diseño, en parte sin implementar) |

| Carpeta | Qué hay |
|---|---|
| `boxd/` | El reloj (Go): cajas, gates, estado, publicación |
| `boxctl/`, `panel/` | CLI para operar nodos y servir el tablero (Python y HTML, sin dependencias) |
| `caja/`, `image/` | Lo que corre adentro de una caja, y un Dockerfile de ejemplo |
| `host/`, `config/`, `install.sh` | Lo que corre en un nodo: firewall, timers, configuración e instalador |
| `plugin/`, `examples/` | Plugin de Claude Code y harness de ejemplo |
| `ops/`, `tests/` | Demos y tests de `boxctl` y los scripts; los de `boxd` están junto al código |

## Contribuir

`make test` corre todo lo que no necesita Docker ni red. El resto está en
[`CONTRIBUTING.md`](CONTRIBUTING.md).

## Licencia

[MIT](LICENSE).
