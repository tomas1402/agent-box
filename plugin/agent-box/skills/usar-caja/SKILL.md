---
name: usar-caja
description: Usar cuando hay que resolver un work item (bug, historia, ticket) con agent-box, o cuando piden "trabajalo en una caja", "abrí una caja para el 123", "mandalo por el reloj", "publicá el PR". Lleva el trabajo por una caja de boxd de punta a punta: alta, preparación, refinamiento con plan de e2e, e2e primero, implementación, revisión por otro agente, ensayo y publicación. El PR lo abre boxd, nunca el agente.
---

# Trabajar un work item en una caja

Vos orquestás. No abrís el PR, no comentás el ticket y no decidís que los tests pasaron: eso lo
hace `boxd` corriendo los gates desde afuera. Tu trabajo es que lleguen en verde.

`boxd` lee sus opciones de `~/.config/agent-box/boxd.conf` (imagen, runtime, docker), o del
archivo que diga la variable `AGENT_BOX_CONF` si te pasaron una. Si
`boxd lista` falla porque no encuentra `boxd`, pedile a la persona que corra `make install` en el
repo de agent-box. `boxd ayuda` lista todos los verbos.

## Antes de empezar

Necesitás cuatro cosas. Si falta alguna, preguntá; no la inventes.

1. El número del work item y su título.
2. El worktree: un clon propio del repo (`git clone URL DIR`), parado en la rama de trabajo. Si
   es un `git worktree`, el alta lo pasa a clon propio ahí mismo, con lo que tenga sin commitear.
3. El harness de ese repo: el JSON con sus gates. No lo escribas vos ni lo edites para que algo pase.
4. Los criterios de aceptación de la US, uno por línea con su clave (`AC1: ...`), y los umbrales de
   carga si la US los trae. Son lo que se refina en el paso 3.

## Recorrido

1. **Alta.** `boxd --aplicar caja alta --wi ID --worktree DIR --config HARNESS --titulo "TITULO"`
2. **Preparar.** `boxd --aplicar preparar --wi ID` instala dependencias adentro de la caja.
3. **Refinar.** Es el paso que decide si el e2e va a servir. Ver la sección de abajo. Termina con
   un plan validado por boxd y aprobado por un revisor automático; sin eso, `boxd paso` y
   `boxd publicar` frenan (si el harness tiene `reglas.planE2E`).
4. **El e2e primero.** Escribí (o delegá) los journeys del plan, y corré su gate con
   `boxd paso --wi ID --gate NOMBRE`. Cada journey tiene que fallar (`ROJO` en la línea del gate
   y `paso: gate_rojo`), y por el motivo correcto: leé el final de la salida que muestra boxd.
   boxd anota por AC lo que vio en sus pasos; `publicar` se niega (`sin_rojo_inicial`) si algún
   AC nunca falló antes de pasar. Un e2e que nunca falló no prueba nada.
   - **Cada criterio, citado.** El título de cada test e2e lleva el id del criterio que prueba
     (`AC1`, `AC2`, en el orden del ticket si el ticket no los numera):
     `test("AC2: rechazo 4xx, el cliente puede reintentar", ...)`. El panel cruza esos ids con
     los criterios del ticket y con el reporte del gate; un criterio que ningún test aprobado cita
     queda "sin test".
   - **Evidencia que se ve.** En el punto donde el test demuestra el criterio, dejá la prueba en
     `.caja/evidencia/` del worktree, con el id al principio del nombre: una captura
     (`await page.screenshot({ path: ".caja/evidencia/AC2-reintentar.png" })`), un video o una
     traza de Playwright, o para un e2e de API el pedido y la respuesta
     (`.caja/evidencia/AC1-respuesta.json`). El panel la muestra como galería. No se commitea.
5. **Implementar.** Un solo escritor por worktree. Si delegás, el encargo dice: el objetivo, los
   archivos que puede tocar, lo que no puede hacer (push, PR, tracker, editar el harness) y la
   evidencia que tiene que devolver. Los tests se corren con `boxd paso`, que los corre adentro de
   la caja; no en la máquina. `paso` ve el worktree como está, con o sin commit. Cuando los gates
   pasan, commiteá: la revisión y la publicación son sobre un commit.
6. **Revisar.** Leé el diff vos, no el resumen de quien lo escribió. Si el harness exige veredicto,
   lo da alguien que no sea el autor (otro agente, de ser posible otro modelo, o una persona):
   `boxd veredicto --wi ID --aprueba --quien NOMBRE --nota "qué miró"`, o `--rechaza --nota "motivo"`.
   En NOMBRE va quién revisó de verdad. No puede ser el nombre ni el mail del autor del commit.
   Con `reglas.informe` la nota es obligatoria y `publicar` escribe `.caja/informe.html`: un tablero
   de una pantalla, con la captura al centro. Si varios WI son un stack, el mismo `"feature"` (y
   `"orden"`) en cada harness los junta en ese tablero, cada PR con su evidencia. Vale para ese
   commit: un commit nuevo pide revisión nueva.
7. **Ensayo.** `boxd --aplicar publicar --wi ID` corre todos los gates y no escribe nada. Repetí
   hasta `ensayo_verde`.
8. **Publicar.** Solo con el visto bueno de la persona para pushear la rama. Después:
   `boxd --aplicar --salida ejecutar publicar --wi ID --descripcion ARCHIVO`. `ejecutar` vale para
   cualquier proveedor. La descripción es opcional pero conviene: un Markdown, guardado fuera del
   repo, con una sección `## Qué cambia` y otra `## A tener en cuenta al revisar`; boxd las copia
   al comentario del ticket junto con los e2e y los gates. Con `--salida ejecutar` hace falta
   `--docker` (si no, `sin_docker`). boxd empuja el commit que fijó al empezar (el del veredicto),
   desde su propio repo y a la rama que él calcula (la registrada en el alta o
   `branchPrefix`+ID, nunca `main`/`qa`/el destino del PR), fast-forward y con la identidad de
   quien corrió `sudo`; reusa el PR si ya existe y está en ese commit, o lo abre, y comenta una
   vez. No commitees mientras corre `publicar`: si el HEAD cambia, no sale nada (`sha_cambio`). Además adjunta el reporte e2e al work item y comenta la tabla AC, journey, rojo inicial y
   verde final. Si frena, el motivo sale en la línea de error: leelo antes de reintentar.
9. **Aprobar, con consentimiento.** Mostrale a la persona el veredicto de la caja
   (`boxctl aprobar --wi ID` sin `--aplicar` dice qué votaría y por qué) y preguntale si aprueba
   el PR. Solo con su sí explícito en ese mensaje: `boxctl aprobar --wi ID --aplicar`. Vota
   aprobado y deja registro; no mergea. Un veredicto `frena` o `incompleta` no se aprueba: se
   arregla. La persona también puede aprobar con el botón del panel.
10. **Cerrar.** Pasale a la persona el link del PR que imprime boxd y `boxd --aplicar caja baja --wi ID`.
   Si el harness no tiene tracker (`"provider": "ninguno"`), boxd deja el work item `listo` sin
   abrir PR: decíselo así, sin inventar un link.

## Refinar: de cada AC sale un journey

Un refinamiento pobre produce un e2e pobre, y un e2e pobre deja pasar un trabajo incompleto. Acá se
gastan tokens a propósito: es más barato que descubrir en QA que el e2e no probaba nada. Nadie
aprueba el plan a mano; lo aprueba un revisor automático, así que el plan tiene que defenderse solo.

**1. Pasá los criterios a boxd (lo hace quien orquesta, desde el host).** Un archivo
`{"acs": ["AC1: ...", "AC2: ..."], "carga": {"p95Ms": 500}}` fuera del repo, y
`boxd refinar --wi ID --acs ARCHIVO`. `carga` es opcional y solo pisa lo que la US trae. El plan no
declara sus propios criterios: si lo hiciera, se certificaría solo.

**2. Leé la US completa, no solo los AC.** Como/Quiero/Para dice quién usa el cambio y para qué.
Si un AC admite dos lecturas, o no se puede observar desde afuera ("el sistema es rápido"), no lo
interpretes: preguntá, o proponé una versión medible y dejala escrita en el título del journey.

**3. Un journey por AC, titulado `AC<n>: <texto>`.** Es la clave con que boxd junta el rojo, el
verde y la tabla del board; sin el prefijo el AC queda sin evidencia. Un journey es un recorrido
de punta a punta de quien usa el sistema (abrir la pantalla, llamar al endpoint real, leer el
resultado), no un test de una función. Si un AC necesita varias comprobaciones, son pasos del
mismo journey; boxd rechaza dos journeys del mismo AC.

**4. Casos negativos adentro del journey.** Por cada AC preguntate qué pasa si no se cumple: el
usuario sin permiso, el dato que no existe, el tenant ajeno, el input vacío o enorme, el servicio
de abajo que no responde. Todo AC que toque datos de clientes lleva el paso "el tenant B no ve lo
del tenant A" (en un sistema multi-tenant no es opcional). Un AC solo con camino feliz no se
aprueba.

**5. Clase, stack y datos de cada journey.**

| Clase | Cuándo | Qué declara |
|---|---|---|
| `funcional` | Un servicio, una pantalla o un endpoint | `stack` con ese servicio |
| `compuesta` | Cruza servicios (front + API + core) | `stack` con todos, mínimo dos; y el AC se prueba cruzándolos de verdad |
| `carga` | El AC habla de volumen, tiempo o concurrencia | `datos.tenants`, `datos.volumen` y `umbrales` |

El `stack` es siempre local: docker compose o la arquitectura equivalente, con fixtures o datos
generados. Nunca QA, ni un ambiente compartido, ni datos reales de clientes. boxd rechaza un stack
con un host que no sea local. Si el harness declara `stack.servicios`, el journey solo nombra esos.
`datos` dice qué fixtures necesita (nombrados, reproducibles), el volumen y la cantidad de tenants:
sin datos concretos el journey no se puede montar y el plan no pasa la validación.

**6. Carga: umbrales y volumen.** Salen de la US. Si la US no los trae, rige el default de boxd
(p95 < 1 s, 0% de errores, 3 tenants x 100.000 registros), que el repo o la US pueden pisar. No
inventes umbrales más flojos para que pase: si el default no tiene sentido para este AC, decilo en
el plan y pedí que la US lo defina. El gate `carga` deja un JSON resumen (p95, tasa de errores,
throughput, tenants y registros) y boxd lo compara con los umbrales; un volumen menor al
declarado no cuenta. El generador de datos corre en el stack local, no contra QA.

**7. Costo.** Cada journey estima `costo` en horas y tokens. Montar un stack compuesto o una carga
de cientos de miles de registros cuesta: ponelo a la vista, no lo escondas. Tiempo de corrida
cuenta: un gate de carga de 40 minutos necesita su `timeoutSec` en el harness.

**8. Effort.** Si lo que descubriste (stack compuesto, carga, datos que no existen) cambia el
tamaño de la US, agregá `"effort": {"actual": N, "propuesto": M, "motivo": "..."}` al plan. boxd no
lo escribe en el board: lo decide la persona en el planning.

**9. Escribí `.caja/e2e-plan.json`:**

```json
{"journeys": [
  {"titulo": "AC1: el usuario ve sus pedidos y solo los suyos",
   "clase": "compuesta", "stack": ["front", "api", "core"],
   "datos": {"fixtures": ["usuario-a-con-40-pedidos", "usuario-b-otro-tenant"], "tenants": 2},
   "costo": {"horas": 3, "tokens": 120000}},
  {"titulo": "AC2: la lista de 100.000 pedidos carga en menos de 1 s",
   "clase": "carga", "stack": ["api", "core"],
   "datos": {"fixtures": ["generador-pedidos"], "tenants": 3, "volumen": 100000},
   "umbrales": {"p95Ms": 1000, "errorPct": 0},
   "costo": {"horas": 5, "tokens": 200000}}
 ],
 "effort": {"actual": 3, "propuesto": 8, "motivo": "stack compuesto y carga"}}
```

**10. Validación y revisor.** `boxd plan validar --wi ID` chequea sin juzgar: cada AC tiene su
journey, ninguno vacío ni duplicado, todos con stack y datos, y los de carga con umbrales
(heredan el default si no los traen). Imprime todos los problemas juntos; corregí y repetí. Con
el plan validado, otro agente (no el que lo escribió) lo critica contra los AC: ¿cada AC se prueba
de verdad y no de costado?, ¿están los negativos?, ¿los datos alcanzan?, ¿el stack es el mínimo
honesto? Y anota: `boxd plan veredicto --wi ID --aprueba --quien agente-revisor`, o
`--rechaza --nota "motivo"`. La aprobación vale para ese archivo: si lo tocás de nuevo
(`plan_cambiado`), hay que validar y revisar otra vez.

## Un bug urgente

Si la persona dice que es urgente y el harness declara `urgente`:

1. `caja alta ... --urgente` y `preparar`. Sin refinar ni plan de e2e.
2. Escribí el test que reproduce el bug y corré `boxd paso --wi ID --gate repro`: tiene que dar rojo.
3. Arreglá y corré `boxd publicar --wi ID --urgente`. Abre el PR en **borrador**: pasale el link a
   la persona y decile que todavía no se puede mergear.
4. Sin esperar a nadie: revisión de otro agente (`boxd veredicto`) y `boxd publicar --wi ID`. Corre
   todo y saca el borrador. Recién ahí está listo.

Si boxd dice `urgente_excluido`, el arreglo toca un área sensible: repetí el alta sin `--urgente`.

## Trabajo sin work item

No inventes un WI ni frenes para pedirlo: usá un id que diga qué es (`arreglo-login`) y
`--titulo`. Si el harness pide plan de e2e, los criterios de `refinar --acs` los escribís vos a
partir del pedido y se los mostrás a la persona. El PR sale sin vincular. Si después amerita uno, creálo y vinculá el PR. Para varias
cajas del mismo WI, `123-api` y `123-web` cuelgan las dos del 123.

## Cuando algo frena

| boxd dice | Qué hacer |
|---|---|
| `gates_rojos` | Leé el final de la salida del gate que muestra boxd, arreglá, y de nuevo |
| `sin_dependencias` | La limpieza de disco borró `node_modules` de un worktree quieto. Corré `boxd preparar` y seguí; el código está intacto |
| `sin_rojo` | Carril urgente: boxd no vio fallar el test que reproduce el bug. Corré `boxd paso --gate repro` sin el arreglo |
| `urgente_excluido` | El arreglo toca un área sensible: caja normal |
| `pr_abierto` | El PR ya no es borrador: `publicar` sin `--urgente` |
| `sin_tests` | El commit cambia código y no trae tests: escribí el test y **commitealo** (un test sin commitear no cuenta), no desactives la regla. Se mide desde el commit del alta |
| `sin_veredicto`, `veredicto_viejo` | Falta la revisión de este commit (paso 6) |
| `veredicto_autor` | `--quien` es el autor del commit. Tiene que firmar otro |
| `reglas_git` | boxd no pudo leer la rama, el commit o su autor con git, y sin eso no evalúa las reglas. Mirá el detalle (repo roto, commit del alta que ya no existe); no hay forma de saltearlo |
| `worktree_enlazado` (en `caja alta`) | El directorio es un `git worktree` y no se pudo pasar a clon propio; el mensaje dice por qué (un merge a medias, por ejemplo). Resolvelo o usá `git clone`. Si la caja ya existía, la persona corre `boxd --docker --aplicar migrar --wi ID` |
| `rama_protegida`, `rama_invalida` | La rama de salida sería `main`, `qa`, el destino del PR o un nombre inválido. No la cambies vos: avisá |
| `entrega` | boxd no pudo traer el commit de la caja a su repo (bundle o repo roto, clon shallow). Pasale el detalle a la persona |
| `sha_cambio` | El HEAD cambió mientras corrían los gates. Repetí `publicar` (y el veredicto, si el harness lo pide) sin commitear en el medio |
| `arbol_sucio` | Hay archivos versionados modificados sin commitear: lo que corren los gates no es lo que sale. Commiteá (y pedí veredicto de nuevo si el harness lo exige) o descartá el cambio |
| `sin_remoto`, `remoto_no_permitido` | El harness no dice a qué repo se publica (falta `tracker.orgUrl`/`project` o `tracker.remote`), o la URL no es https al repo del tracker. Lo arregla quien mantiene el harness: avisá. El `origin` del clon no cuenta |
| `clon_no_confiable`, `alternates` | boxd no puede ubicar el clon de una caja vieja, o el clon declara objetos en otro directorio. Avisá; no toques el `.git` |
| `sin_datos` | La caja está apagada y boxd no tiene su último commit: `boxd retomar --wi ID` |
| `migracion_rota` | Una migración falló y no pudo volver atrás. No publiques ni reintentes: pasale el detalle a la persona (`boxd estado --wi ID`) |
| `sin_docker` | `--salida ejecutar` sin `--docker`. La salida real corre los gates en la caja |
| `pr_otro_commit` | El PR abierto de la rama no está en el commit que boxd fijó. Repetí `publicar` una vez; si sigue, alguien empujó a la rama por fuera: avisá |
| `caja_sucia` | La caja tiene un montaje prohibido (el socket de docker, o un `.git` que no es el de su worktree). No lo arregles vos: avisá |
| `veredicto_sin_nota` | La regla informe exige una nota de qué se miró |
| `informe_sin_plan`, `informe_sin_evidencia` | Falta el plan o un archivo por AC en `.caja/evidencia/` (png si el journey toca pantalla). Sin eso no hay `.caja/informe.html` y no se publica |
| `e2e_ausente`, `e2e_viejo`, `e2e_rojo` | El gate de e2e no dejó su reporte en esta corrida, o tiene tests rojos o salteados |
| `credencial_en_la_caja` | La caja tiene un token en su entorno. No lo saques vos: avisá |
| `credencial_vencida`, `credencial_ausente`, `red_caida`, `preflight_error` (en `caja alta` o `preparar`) | Pará y pasale a la persona el mensaje de boxd tal cual. No sigas por otro camino (clon por ssh, tar, gates a mano), no busques la credencial y no uses `--sin-preflight` |
| `presupuesto`, `en_curso` | Hay otra corrida usando la RAM. Esperá y reintentá |
| `boxd: en cola, posición N` (stderr) | El nodo no tiene memoria para el gate todavía: boxd espera solo. No lo cortes ni lo corras a mano |
| Gate rojo con `fallo.causa` `memoria`, `red` o `timeout` | boxd ya lo reintentó una vez. Si `fallo.escalado`, pasale a la persona `fallo.diagnostico` tal cual (`boxd estado --wi ID`) |
| `caja_ausente` | El contenedor de la caja no existe: avisá, no la recrees vos |
| `plan_sin_validar`, `plan_sin_veredicto`, `plan_rechazado`, `plan_cambiado` | Falta o cambió el plan de e2e: paso 3 |
| `plan_invalido` | La validación lista los huecos del plan: corregilos todos y repetí |
| `sin_rojo_inicial` | Un AC nunca falló en un `boxd paso`: corré su e2e antes de implementar |
| `ac_sin_verde` | El reporte e2e final no tiene verde para ese AC (o está salteado) |
| `carga_umbral`, `carga_sin_reporte`, `carga_vieja`, `carga_formato` | El gate de carga no dejó un reporte fresco que cumpla los umbrales del plan |
| `adjunto` | No se pudo subir el reporte e2e al work item: avisá, no reintentes en loop |
| `escalado` | Tres fallos seguidos en el mismo gate. Pará y contale a la persona qué probaste; solo ella corre `boxd destrabar` |

## Lo que no se hace

- Editar el harness, saltear o marcar `skip` un test, o bajar una regla para que algo pase.
- Pushear, abrir el PR o escribir en el tracker por fuera de `boxd publicar`.
- Decir "listo" sin haber visto `ensayo_verde` o `publicado` en la salida de boxd.
- Meter credenciales en la caja.
