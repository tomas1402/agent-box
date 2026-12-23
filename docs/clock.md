# El reloj: una caja por work item

Diseño vigente de `boxd`, el daemon del reloj. Un work item (WI) entra a una caja y
sale como PR solo si un proceso que no es el agente vuelve a correr los gates y todos
dan cero. El agente edita y prueba. No actualiza el WI, no abre el PR y no se sube la RAM.

El mecanismo es el de cualquier cerradura: un archivo de instrucciones largo no se cumple;
se cumple el programa que corre el check y niega la salida.

Se puede ver andando, sin Azure y con docker local, con `ops/demo-caja.sh` (alta, publicar,
baja) y `ops/demo-etapas.sh` (como se deduce la etapa de una caja).

## Piezas

1. **boxd**: un binario por nodo. Dueño de las cajas, de la RAM y de las credenciales de
   escritura (tracker y permiso de abrir PRs). Vive en `boxd/`.
2. **El estado**: un archivo JSON por WI en el host (`--estado-dir`, o `AGENT_BOX_ESTADO`, o
   `~/.local/share/agent-box/wi`; en un nodo, `/var/lib/agent-box/wi`). Lo escribe solo boxd.
   Cada WI tiene un lock (`<id>.lock`, flock): dos `publicar`, o un `latido` en medio de un
   `publicar`, no se pisan el estado.
3. **El panel** (`boxctl panel`): lee ese estado y lo muestra. Si el panel esta caido, el
   reloj sigue frenando la salida.

La herramienta que abre las sesiones de los agentes no se reemplaza: abre la terminal adentro
de la caja y no conoce los gates.

## Verbos

| Verbo | Que hace |
|---|---|
| `caja alta --wi ID --worktree DIR --config harness.json [--titulo T] [--ticket N\|ninguno] [--urgente]` | Admite el WI (ver "Con y sin work item" y "Carril urgente"): lee el `harness.config.json` una vez y guarda en el estado los gates, el setup, las reglas, el artefacto e2e y el destino del PR. Con `--docker --aplicar` crea la caja `box-<id>` (etiqueta `agent-box.wi`, sin `--env-file`). La caja trabaja sobre un clon propio (`git clone`). Si el directorio es un `git worktree`, el alta lo pasa a clon propio ahi mismo (`convertido: true`); si no puede, lo deja como estaba y responde `worktree_enlazado` con el motivo. Registra la rama de salida y la URL del remoto, que sale del harness (ver "Clon propio y entrega"). Opciones del operador: `--remoto URL`, `--commit-base SHA` (contra que commit se mide `testsConCodigo`; por defecto el HEAD del alta) y `--clon RUTA/.git` (solo cajas de modelo viejo). |
| `caja baja --wi ID` | Borra la caja. El worktree queda en el host. |
| `preparar --wi ID` | Corre el `setup` del harness adentro de la caja (`npm ci`, etc.). |
| `paso --wi ID --gate NOMBRE` | Corre un gate para ver el avance. No publica y deja el log para el panel. |
| `publicar --wi ID [--urgente] [--descripcion ARCHIVO]` | La unica salida (ver abajo). Con `--urgente`, los gates cortos y un PR en borrador. |
| `estado --wi ID` | El estado guardado de un WI. |
| `lista [--observar] [--metricas] [--quieta-dias N]` | Todas las cajas: fase, etapa, RAM y CPU. Es lo que lee el panel. Marca con `quietaDias` las que no terminaron y no tienen actividad hace N dias o mas (7; 0 no marca). Solo informa: no borra ni para nada. |
| `harness --wi ID --config ARCHIVO` | Lleva a una caja viva un cambio del harness sin baja y alta (ver "Harness en una caja viva"). Sin `--aplicar` muestra la diferencia. |
| `latido [--wi ID]` | Recalcula la etapa mirando los archivos de la rama. |
| `destrabar --wi ID` | Vuelve a habilitar `publicar` despues de un `escalado`. |
| `reabrir --wi ID` | Saca un WI de `listo`. |
| `comentar --wi ID --informe JSON` | Vuelve a dejar el comentario de un `publicar`. |
| `refinar --wi ID --acs ARCHIVO` | Guarda los criterios de la US (y los umbrales de carga que traiga) tal como los pasa el host. Invalida un plan ya validado. |
| `plan validar --wi ID` | Valida `.caja/e2e-plan.json` contra esos criterios y guarda la copia que vale, con su hash. Lista todos los problemas juntos. |
| `plan veredicto --wi ID --aprueba\|--rechaza --quien NOMBRE [--nota T]` | La revisión automatica del plan contra los criterios. Vale para ese hash. |
| `cerrar --wi ID` | Pasa a `cerrado` un WI (tambien uno `listo`) cuyo PR se mergeo: lo confirma en el tracker y anota el commit mergeado. Con `--docker --aplicar` quema la caja enseguida. |
| `quemar (--wi ID \| --cerradas)` | Borra todo lo de una caja cerrada en el nodo (ver "Quemar"). Sin `--aplicar` lista lo que borraria. |
| `enfriar [--wi ID]` | Para las cajas sin actividad real (ver "Enfriar"). Lo corre el timer `agent-box-enfriar`. |
| `tiempos` | Horas de caja, hora reloj y paralelismo (ver "Tiempos"). Lectura: corre siempre. |
| `retomar --wi ID` | Arranca una caja fria. `paso`, `preparar` y `publicar` lo hacen solos. |
| `migrar --wi ID` | Pasa una caja del modelo viejo a clon propio (ver "Clon propio y entrega"). Sin `--docker --aplicar` dice lo que haria. |
| `olvidar --wi ID` | Saca el WI del estado (a `olvidados/`) y quema la caja; se niega si hay trabajo sin publicar. |

Los verbos que crean, borran o publican (`caja alta`, `caja baja`, `preparar`, `publicar`) no
hacen nada sin `--aplicar`: muestran lo que harian. `paso` y los de lectura corren siempre.

## Estados (fase)

| Fase | Quien la pone | Que es verdad |
|---|---|---|
| `admitido` | `caja alta` | Hay caja y worktree. Todavia no se toco ningun archivo. |
| `trabajando` | el primer archivo tocado (lo ve `latido`) | Se esta editando. No dice nada de los gates. |
| `listo` | `publicar` con todos los gates duros en cero | Gates duros verdes en una corrida de boxd, evidencia e2e fresca, comentario escrito en el WI y PR abierto. |
| `frenado` | `publicar` con algun gate o chequeo en rojo | Se anota que fallo (`ultimoGate`) y la cola del log. El agente sigue editando. |
| `escalado` | 3 `publicar` seguidos que fallan en el mismo gate | `publicar` rechaza hasta que una persona corre `destrabar`. La caja no se borra. |

No existe un estado "el agente dice que ya testeo". Un `paso` del agente corre un gate y deja
el log; `publicar` lo ignora y corre todo de nuevo.

## Etapa

Ademas de la fase, cada caja expone en que esta (`latido` y `lista --observar`): `sin-cambios`,
`codigo`, `tests`, `e2e`, `docs`, `gates`, `publicando` o `inactiva` (10 minutos sin tocar un
archivo). La etapa sale de los archivos de la rama y del gate que se esta corriendo, no la
declara el agente. El estado tambien guarda cuantos archivos toco la rama por clase y los
ultimos eventos.

## Con y sin work item

`--wi` es el id de la caja, no el del work item. El PR, el comentario y el adjunto se cuelgan del
**ticket**, que sale de:

1. `--ticket N` en el alta, si se dio;
2. si no, el numero con el que empieza el id: `123`, `123-api` y `123b` cuelgan del 123, asi un
   mismo WI puede tener una caja por repo;
3. si el id no empieza con un numero (`arreglo-login`), o con `--ticket ninguno`, no hay ticket.

Sin ticket el PR sale igual, sin vincular; no se comenta ni se adjunta nada, y el resultado de los
gates queda en la descripcion del PR. Conviene pasar `--titulo`: es el titulo del PR.

## Carril urgente

Para un bug que no puede esperar la suite completa. No saca controles: corre unos antes del PR y el
resto con el PR ya abierto, en **borrador**. GitHub no deja mergear un borrador. Azure DevOps en
borrador deshabilita los votos y no corre las validaciones, pero su documentacion no dice que
completar este bloqueado: ahi el freno firme es una politica de aprobacion en la rama destino.

| | Antes del borrador (`publicar --urgente`) | Antes de sacarlo de borrador (`publicar`) |
|---|---|---|
| Gates | `urgente.gates` y `urgente.repro` | Todos los duros y el e2e fresco |
| Test que reproduce el bug | boxd lo tiene que haber visto fallar | Idem |
| Revision de otro | No | Si, del commit que sale |
| Plan de e2e e informe por criterio | No se piden | No se piden |

El harness lo declara; sin esta seccion, `caja alta --urgente` se niega (`urgente_config`):

```json
"urgente": {
  "gates": ["lint", "type-check"],
  "repro": {"name": "repro", "cmd": "<corre solo los tests que toca la rama>"},
  "excluir": ["facturador"]
}
```

Orden: `caja alta --urgente`, `preparar`, escribir el test, `paso --gate repro` (tiene que dar rojo),
arreglar, `publicar --urgente`, revision, `publicar`.

- **Rojo.** Cuenta si el comando termino con exit 1 a 123 y la rama ya toca un test. No distingue un
  test que falla de uno que no compila. `repro` no puede dar 1 cuando no hay tests que correr: que
  salga con 125.
- **Areas excluidas** (`urgente_excluido`). Por la ruta de lo que toca la rama: autenticacion, login,
  guards, tenant, permisos, cifrado, secretos, pagos, cobranza, migraciones, esquemas y SQL, mas
  `urgente.excluir`. Peca de mas. Lo que la ruta no dice (una query sin filtro en un servicio
  comun) no lo ve: para eso esta la revision antes de sacar el borrador.
- Si el PR de la rama ya no es un borrador, `publicar --urgente` se niega (`pr_abierto`): le meteria
  commits sin la suite a algo que se puede mergear.
- `borrador_abierto` no es `listo`: la caja sigue `trabajando` hasta el `publicar` completo.

## La unica salida: `publicar`

`boxd publicar --wi <id>` corre en el host, no en la sesion del agente:

1. Frena de entrada si el WI esta `escalado`, ya esta `listo`, otro `publicar` tiene el lock
   (`en_curso`), la sonda ve credenciales o montajes prohibidos en la caja
   (`credencial_en_la_caja`, `caja_sucia`; en una caja de clon propio, tambien cualquier `.git`
   montado que no sea el de su worktree) o el burst no entra en el presupuesto del nodo
   (`presupuesto`). Con `--salida ejecutar` y sin `--docker` se niega (`sin_docker`): los gates
   que habilitan una salida corren en la caja. El ensayo si corre sin `--docker`.
   Despues calcula la rama de salida (la registrada en el alta o `branchPrefix`+ID; nunca la
   del HEAD del worktree) y se niega si es `main`, `master`, `qa`, `develop`, `dev` o el
   `prTarget` (`rama_protegida`), o si no es un nombre de rama (`rama_invalida`). Y **fija el
   commit**: importa el HEAD de la caja al repo de boxd (`entrega` si no se puede). Ese commit
   es el del veredicto (su SHA y su autor se leen del repo de boxd), el que se recompara al
   final y el unico que se empuja. Si el worktree tiene archivos versionados modificados sin
   commitear, se niega (`arbol_sucio`): los gates corren sobre los archivos y certificarian
   algo que no sale. Los archivos sin trackear no cuentan (los gates dejan reportes): hasta
   que la puerta corra en un contenedor nuevo desde el commit, un archivo sin trackear
   todavia puede influir en un gate o satisfacer `testsConCodigo`.
2. Sube el techo de RAM de esa caja al burst, corre los gates y lo baja al terminar, aunque
   fallen.
3. Corre cada gate `hard: true` del `harness.config.json`, adentro de la caja con `--docker`.
   Cada gate tiene plazo (`timeoutSec`; sin el, 30 minutos). Al vencer se mata el grupo de
   procesos del gate adentro de la caja, se confirma que termino y el gate cuenta como fallo
   (exit 124, sin reintento; ver "Plazo vencido"). Un fallo que ya estaba en la base
   (`baseline`, marcado `preexisting`) no frena, salvo que sea del nodo: memoria, plazo,
   caja muerta, gate que no llego a correr o reporte de tests que falta bloquean siempre,
   aunque la base tenga ese gate rojo con el mismo exit.
4. Antes de correr ningun gate ya aplico las reglas del harness (`reglas`), que no gastan RAM
   ni cuentan como fallo: `testsConCodigo` (un commit que cambia codigo tiene que traer tests o
   e2e; si no, `sin_tests`. Una caja vieja sin commit del alta en el estado no adopta el HEAD
   de ahora al repetir el alta: la regla da `reglas_git` hasta que el operador pase
   `--commit-base`. Se mide sobre el diff del commit fijado contra el commit del alta,
   que esta en el estado: un test sin commitear en el worktree no llega al PR y no cuenta.
   Limite conocido: si la rama trajo commits de `prTarget` posteriores al alta, sus archivos
   entran en la cuenta) y `veredicto` (alguien que no es el autor aprobo exactamente este
   commit; si no, `sin_veredicto`, `veredicto_rechazado` o `veredicto_viejo`). La revision se
   anota desde el host con `boxd veredicto --wi ID --aprueba|--rechaza --quien NOMBRE`.
   Las reglas fallan cerradas: si para evaluarlas hace falta git y git no responde (no se
   pueden listar los archivos de la rama, no existe el commit del alta, no se puede leer el
   commit o su autor), `publicar` se niega con `reglas_git`. Una regla nunca se saltea.
5. Exige evidencia e2e en la ruta que declara `e2e.artifact`: tiene que existir, estar dentro
   del worktree y haberse reescrito durante esta corrida. Si es un reporte conocido, tiene que
   estar verde:
   - reporte JSON de Playwright: al menos un test esperado, y ninguno fallido, inestable
     (`flaky`) ni salteado. Un test salteado no es verde.
   - reporte JSON de jest: al menos un test pasado, y ninguno fallido, pendiente, `todo` ni
     suite fallida.
   - journey propio: `ok` en true y todos los pasos en `ok`.
   Un parrafo en el chat no cuenta.
6. Solo si todo da cero, en este orden:
   0. Recompara: lee de nuevo el HEAD de la caja. Si ya no es el commit fijado (alguien
      commiteo mientras corrian los gates), no sale nada: `sha_cambio`. No cuenta como fallo.
   1. `git push` del commit fijado a la rama de salida (`<sha>:refs/heads/<rama>`), solo
      fast-forward (nunca force). Sale **del repo de boxd** y va a la URL registrada en el
      alta: no se corre git en el worktree ni se lee su config, y no hace falta permiso de
      escritura sobre el worktree. Corre como quien invoco `sudo boxd` (`SUDO_USER`: la
      persona, o su agente con su sesion), si no como el dueño del worktree, o como
      `--push-como USUARIO` (`actual` = el que corre boxd): ese usuario tiene que tener la
      credencial de git del remoto. Sin commit importado o sin URL no empuja (`sin_commit`,
      `sin_remoto`).
   2. Busca los PR de la rama hacia `prTarget`. Uno abierto se reusa (no se abre otro) solo si
      el tracker lo muestra en el commit fijado; si muestra otro, o no informa cual, frena con
      `pr_otro_commit` (alguien empujo a la rama por fuera del reloj, o el tracker todavia no
      refresco: repetir `publicar`). Uno ya mergeado con el mismo commit deja el WI `listo`
      sin abrir nada. Si no hay, abre el PR y lo vuelve a consultar por el numero que devolvio
      su creacion (otro PR abierto de la rama no cuenta): si el tracker no lo muestra en el
      commit fijado, tambien `pr_otro_commit` y el WI no queda `listo`. El reporte e2e se
      adjunta desde una copia de boxd de los bytes ya validados, no reabriendo la ruta del
      worktree.
   3. Recien con el PR, el comentario en el WI. Se guarda el commit comentado (`comentado`): un
      reintento sobre el mismo commit no vuelve a comentar.
   Si un paso falla, el WI queda `frenado` con `push`, `pr`, `pr_otro_commit` o `wi`, y el motivo (stderr de la
   CLI, sin URLs con credenciales ni tokens) sale en la respuesta y en los eventos. Nunca mergea
   ni deploya. El comentario incluye solo las lineas de la salida de los
   gates que empiezan con prefijos conocidos (`jest: `, `lint: `, `ya estaba roto en `,
   `inestable `); el resto de la cola nunca se copia, porque ahi puede aparecer un secreto.
7. Deja el WI `listo`, o `frenado`/`escalado` con el gate que fallo.

### Clon propio y entrega

Cada caja trabaja sobre **un clon propio** del repo (`git clone URL DIR`), no sobre un
`git worktree`: la caja monta solo ese directorio, con su `.git` adentro. El `.git` del clon
del workspace nunca entra a una caja nueva, asi que el agente no puede plantar hooks ni config
en un repo que despues usa otra persona u otra caja.

Si quien da el alta armo el directorio con `git worktree add`, `caja alta --aplicar` lo convierte
en el lugar, despues del preflight: conserva el commit, la rama, lo que esta en stage y lo que esta
sin commitear, y comprueba que `git status` de lo mismo antes y despues. El clon nuevo trae la rama
actual y la rama destino; las otras ramas quedan en el clon del que colgaba. Lo corre un script
(`clonpropio.sh`) en `--contenedor-clon` como `--usuario`, o en el host como el dueño del
directorio, nunca como root. Se niega con un merge o rebase a medias, con conflictos en el indice o
con sparse checkout. Las cajas dadas de alta con el modelo viejo no se tocan: van con `migrar`.

El trabajo sale de la caja como dato, no como repo. Los objetos del clon no se leen nunca en
el lugar (ni como alternativa de otro repo: git seguiria sus `alternates` y sus enlaces). Llegan
siempre como un `git bundle`, que el git de boxd verifica (`git bundle verify`) antes de
importarlo a un repo suyo, `<estado-dir>/repos/<id>.git`, que nunca se monta en ninguna caja:

- con `--docker`, el bundle lo arma la caja (`docker exec ... git bundle create - HEAD`). Si la
  caja esta apagada, `paso`, `publicar` y `veredicto` la arrancan; `latido`, `lista --observar`,
  `enfriar` y `quemar` no: para ellos una caja apagada con un commit que boxd todavia no tiene
  es "sin datos" (queda lo ultimo que se vio).
- sin `--docker` no hay caja (el ensayo en la maquina de una persona, los tests): boxd copia los
  archivos de `objects/` a un espejo suyo, confinado y sin seguir enlaces, y arma el bundle
  ahi. Un clon que declara `objects/info/alternates` se rechaza (`alternates`).

El commit nunca sale de un texto que imprimio la caja: sale de lo que quedo en el repo de boxd.

**El host nunca corre git sobre el clon del agente.** La config de ese clon puede ejecutar lo
que quiera en quien corra git ahi (`filter.*.clean`, `diff.external`, textconv, `core.fsmonitor`,
hooks, `core.sshCommand`, `gpg.program`) y no hay lista de opciones que la apague entera. Del
clon, boxd solo lee `HEAD`, los refs, el indice y `info/exclude`, como archivos. Todas las
cuentas se hacen en su repo (`gitobs.go`): el diff y el autor salen de ahi; lo modificado sin
commitear sale de un indice propio de boxd con el worktree como directorio de trabajo
(`diff-files` y `ls-files`), sin filtros. Dos consecuencias: un archivo bajo un filtro (LFS)
figura siempre como modificado, porque boxd no corre el filtro (y con eso `publicar` da
`arbol_sucio`); y un repo con reftable solo se lee con la caja prendida.

**Todo archivo de la caja se abre confinado** (`confinado.go`): cada tramo de la ruta se abre
con `openat` y `O_NOFOLLOW` desde el descriptor del worktree (o del clon), asi que un enlace
simbolico en cualquier parte del camino es un error y no una lectura o escritura en el host.
Vale para los reportes e2e y de carga, la evidencia, el plan, `.caja/informe.html`,
`info/exclude`, `HEAD`, los refs y el indice. Lo que boxd escribe va a un temporal exclusivo
de nombre al azar y se renombra. Un enlace no es evidencia ni reporte (`e2e_ausente`).

**A que remoto se publica lo decide el operador, nunca el clon.** La URL sale del harness
(`tracker.remote`, o `tracker.orgUrl` + `tracker.project` + `tracker.repo` en Azure;
`https://github.com/<tracker.repo>.git` en GitHub) o de `caja alta --remoto URL`, queda en el
estado (`remoto`) y solo vale si es `https`, al servidor del proveedor declarado
(`dev.azure.com`, `*.visualstudio.com`, `github.com` o el de `orgUrl`) y a la misma
organizacion, proyecto y repo que el harness (el mismo nombre de repo en otra organizacion no
vale). Una URL que quedo en el estado solo se usa si la registro el operador con `--remoto`
(`remotoOrigen: operador`); cualquier otra se vuelve a derivar del tracker. Si
no, `remoto_no_permitido`; si el harness no alcanza para armarla, `sin_remoto` (lo dice el
preflight en el alta). El `origin` del clon no se lee: el agente lo puede reescribir. El git
que lleva la credencial de quien corre boxd (el push y los `ls-remote`) va por esa URL, detras
de `--`, desde el repo de boxd o desde `/`. La rama de salida tambien queda en el estado
(`rama`: la del clon en la primera alta si sirve, si no `branchPrefix`+ID; despues no se
vuelve a leer del HEAD).

`boxctl` sigue la misma regla: su git sobre los repos del workspace (`limpiar`, `podar`,
`salvar`, `gc`, `mantenimiento`) corre adentro de la caja (`docker exec -u agent`); con la caja
apagada devuelve `sinDatos` y no corre nada en el host.

**Modelo viejo.** Una caja dada de alta antes de este cambio (un `git worktree` con el `.git`
del clon montado con escritura) sigue funcionando: su estado no trae `modelo` y boxd lo lee
como `viejo`; `lista` y `estado` lo dicen. Tambien entrega por bundle y tambien empuja el
commit fijado. De que clon cuelga ese worktree sale del inventario de boxd, no del archivo
`.git` del worktree (que escribe el agente): el `clon` del estado (`caja alta --clon
RUTA/.git`) o `<WORKSPACE>/<tracker.repo>/.git` del nodo, y se verifica que el clon reconozca
al worktree como suyo. Sin eso, `clon_no_confiable`: no se monta nada ni se lee nada de ahi.
Repetir `caja alta` no la migra (ni cambia su commit del alta ni su rama). Para pasarla a clon
propio: `boxd --docker --aplicar migrar --wi ID`, que

1. le pide a la caja el commit y el indice (como un commit, para que viaje tambien lo que solo
   esta en stage) y la detiene. Con la caja detenida relee `HEAD`, la rama y el indice: si no
   son los del bundle (alguien commiteo en el medio) la vuelve a arrancar y repite, hasta tres
   veces (`migrar_en_movimiento`). Se convierte lo que se leyo con la caja detenida;
2. arma el `.git` nuevo en el estado de boxd con los objetos que llegaron por bundle, verifica
   que esta entero y lo copia al worktree, confinado. Lo que estaba en stage, modificado o sin
   trackear queda igual; el `origin` del clon nuevo es el del harness. El clon original no se
   toca (le queda la entrada del worktree hasta un `git worktree prune`); el stash y las otras
   ramas locales siguen ahi;
3. renombra la caja vieja a `box-<id>-previa` y crea la nueva, sin el `.git` del clon (lo
   instalado adentro se pierde: hay que correr `preparar`);
4. lee los montajes reales de la caja nueva y solo si ninguno expone un `.git` fuera del
   worktree pasa el estado a `clon` y borra la caja vieja.

Si cualquier paso falla, deshace todo: borra la caja nueva, le devuelve el nombre a la vieja y
la arranca si estaba corriendo, saca el `.git` nuevo y repone el archivo `.git` original. El
estado no cambia (`deshecho: true` en la respuesta). Si la vuelta atras tambien falla, no se
informa como deshecha: el error es `migracion_rota`, el detalle de que no volvio queda en el
estado (`migracionRota`) y `publicar` y `migrar` se niegan hasta que una persona lo arregle a
mano y corra `boxd migrar --wi ID --resuelta`. El estado (historial, plan, veredicto,
commit del alta, rama, PR, eventos) no se reconstruye: solo cambian `modelo` y `remoto`.

### Ensayo y salida real

Por defecto (`--salida registro`) `publicar` es un **ensayo**: corre todo y arma los comandos
de `az`, pero solo los anota en el resultado; no escribe nada en el tracker ni abre el PR, y un
ensayo verde (`ensayo_verde`) no deja el WI en `listo`. Si estaba `frenado`, vuelve a `trabajando` y el contador de fallos queda en cero. Un `informe_sin_evidencia` no suma a ese contador. Con `--salida ejecutar` corre la CLI
del proveedor usando las credenciales de `--supervisor-env` (por defecto
`/etc/agent-box/supervisor.env`). El proveedor sale de `tracker.provider` en el harness:
`azure` (CLI `az`), `github` (CLI `gh`, con `tracker.repo` como `dueño/repo` y el work item
como issue) o `ninguno` (los gates deciden y no se escribe afuera). Sumar otro es implementar
la interfaz `Proveedor` en `boxd/internal/reloj/proveedor.go`. Sin `--aplicar`, `publicar` solo lista los gates duros que
correria (`seco`).

El adjunto del reporte e2e por `az rest` todavia no se probo contra un Azure real: probalo primero
con un WI de prueba.

### Viajes e2e en `publicar`

Si el WI tiene viajes fijados (pineados) o propuestas en `e2e/propuestas/<id>.json`,
`publicar` los corre junto con los gates, con evidencia: un viaje de `npx playwright ...` deja
su reporte JSON como artefacto. Una propuesta solo cuenta si su comando arranca con un runner
permitido, corrio en esta pasada y su artefacto es fresco y verde. Un viaje fijado que falla
solo se perdona si una propuesta verde lo reemplaza y cubre los mismos criterios. Ojo: hoy el
CLI no fija viajes (`caja alta` no lee el catalogo); el detalle esta en
[libreria-e2e.md](libreria-e2e.md).

## Evidencia e2e por criterio de aceptacion

Todo esto se enciende con `reglas.planE2E: true` en el harness. Apagada (el default) los harness y
los flujos existentes no cambian; lo unico que corre siempre es el adjunto y la tabla del
comentario (la tabla solo aparece si hay plan).

Fases de un WI con la regla prendida: `alta` -> `preparar` -> **refinar** -> e2e en rojo ->
implementar -> `publicar`.

1. **Refinar.** El host pasa los criterios con `boxd refinar` (el plan no declara los suyos: se
   certificaria solo). La caja escribe `.caja/e2e-plan.json`: un journey por AC, titulado
   `AC<n>: <texto>`, con `clase` (`funcional`, `compuesta`, `carga`), `stack`, `datos` (fixtures,
   volumen, tenants), `umbrales` (carga) y `costo`; mas un `effort` opcional con la correccion que
   propone (boxd no lo escribe en el board). `boxd plan validar` chequea sin juzgar: cada AC tiene
   su journey y ninguno de otro criterio, ninguno vacio ni duplicado (un journey por AC), todos con
   stack y datos, los compuestos con al menos dos servicios, el stack local y, si el harness
   declara `stack.servicios`, solo esos. Un agente revisor (otro, como en `veredicto`) critica el
   plan contra los AC y lo anota con `boxd plan veredicto`. No hay aprobacion humana.
2. **Candado.** Sin plan validado y aprobado, `paso` y `publicar` frenan (`plan_sin_validar`,
   `plan_sin_veredicto`, `plan_rechazado`). La aprobacion vale para el hash del archivo: si cambia
   despues, `plan_cambiado`.
3. **Rojo antes de verde.** `paso` lee el reporte e2e (el de `e2e.artifact`, si se reescribio en
   ese paso) y anota por AC, en el estado del host, si algun test fallo o paso. `publicar` se niega
   (`sin_rojo_inicial`) si algun AC nunca fallo en un paso de boxd, y (`ac_sin_verde`) si el reporte
   final no tiene verde para un journey funcional o compuesto. El AC de un test sale del titulo
   (`AC<n>:`); se leen reportes de jest y de Playwright. Limite: boxd ve que un test fallo, no
   que fallara por el motivo correcto; eso lo mira el revisor.
4. **Carga y stack, siempre locales.** El harness puede declarar
   `"stack": {"compose": "...", "servicios": [...], "destinos": [...]}` y
   `"carga": {"reporte": ".caja/carga.json", "defaults": {...}}`. boxd rechaza en el alta un stack,
   un destino o un gate `carga`/`stack`/`e2e*` que pegue a algo que no sea local (localhost,
   loopback, `host.docker.internal` o un servicio de compose sin punto): nunca QA ni un ambiente
   compartido, con fixtures o datos generados. boxd **no** levanta docker ni corre k6: lo hace el
   gate del harness; boxd valida el reporte resumen. Formato propio:
   `{"p95Ms", "errorPct", "throughput", "tenants", "registros"}`; tambien acepta el
   `--summary-export` de k6 con `tenants` y `registros` agregados en la raiz (la forma de k6 esta
   leida de la documentacion, no probada contra una corrida real). `publicar` exige reporte fresco
   y que cumpla los umbrales y el volumen del plan (`carga_umbral`, `carga_sin_reporte`,
   `carga_vieja`, `carga_formato`, `carga_sin_gate`).
5. **Umbrales de carga.** De menor a mayor prioridad: default de boxd (p95 < 1000 ms, 0% de errores,
   3 tenants x 100.000 registros), `carga.defaults` del harness (por repo) y `carga` del archivo de
   `boxd refinar` (por US). Los journeys de carga heredan lo que no declaran.
6. **Adjunto y tabla en `publicar`.** Despues de abrir o reusar el PR y antes del comentario, sube
   el reporte e2e al work item por REST (`POST _apis/wit/attachments?fileName=...` y `PATCH` del
   work item con una relacion `AttachedFile`), con `az rest`: las mismas credenciales de
   `--supervisor-env`. Requiere `tracker.orgUrl`; sin el o con GitHub se saltea. Se guarda el commit
   adjuntado (`adjuntado`) para que un reintento no suba dos veces; si falla, el WI queda `frenado`
   con `adjunto` y no se comenta. El comentario agrega la tabla `AC | Journey | Rojo inicial | Verde
   final` y conserva las frases `Reloj ... gates en verde` y `E2E: N pasaron, ninguno salteado`, que
   herramientas de afuera buscan en el comentario.

No esta hecho: marcar `[x]` los AC en el campo `AcceptanceCriteria`, pasar el WI a Closed, el
comentario `Plan de e2e` ni el estado por AC y los tokens por fase en el panel.

## Quien puede hacer que

| Accion | Agente, adentro de la caja | boxd, en el host |
|---|---|---|
| Editar el worktree | si | no |
| Correr tests | si | si, y solo la corrida de boxd cuenta para salir |
| `git push` de la rama | si, con un token de solo contents | si: empuja el commit fijado desde su repo, a la rama que calcula el |
| Abrir el PR | no hay permiso de PRs | si |
| Escribir en el tracker | no hay token | si |
| Subir `memory.max` | no | si, dentro del presupuesto del nodo |

Las credenciales de escritura viven en `supervisor.env` (modo 600, root), fuera de la caja. boxd
rechaza una caja que monte `docker.sock` o `supervisor.env`, o que traiga en el entorno un token
(`GH_TOKEN`, `GITHUB_TOKEN`, `AZURE_DEVOPS_EXT_PAT`, `AZURE_DEVOPS_PAT`, entre otros): en ese
caso `publicar` no corre ningun gate. Que la imagen de la caja no traiga `gh` logueado ni sudo
es una condicion de diseño que cumple quien arma la imagen; boxd no lo comprueba. Sin ese corte
el reloj seria un cartel.

## CPU y procesos

Cada caja nace con `--cpus` (los nucleos que ve docker menos dos; `--caja-cpus`) y `--pids-limit`
(4096; `--caja-pids`). Una caja creada antes de que existieran esos techos los recibe en su proximo
gate; si docker no los puede poner, boxd avisa por stderr y el gate corre igual. Los que una caja ya
tiene no se pisan. El techo es por caja: varias a la vez pueden sumar mas que el nodo. No hay cuota
de disco.

## RAM: admision por memoria real

Hasta noviembre de 2026 boxd concedia el burst sumando los techos (`memory.max`) de las cajas
vivas contra un presupuesto fijo (`presupuesto-mb=12288`). Con siete cajas quietas que reservaban
1,2 GB cada una pero usaban 100 MB, un gate de 5 GB se rechazaba o moria por OOM con la mitad del
nodo libre. Ahora, con `--docker`:

1. **Cuanto pide cada gate.** El mayor entre `memMb` del gate en el harness y lo aprendido de
   ese gate en ese repo (`<estado>/aprendido/picos.json`); si no hay ninguno, `--burst-mb`. Nunca
   menos que el techo de edicion ni mas que el tope del nodo (`--presupuesto-mb`, y siempre como
   mucho la memoria total menos el margen). Lo aprendido son cuatro datos separados por gate:
   `picoMb` (el mayor pico de una corrida verde; no baja solo), `ultimoMb` (el de la ultima
   verde), `techoMb` (el techo con el que paso la ultima vez) y `oomMb` (el mayor techo con el
   que murio por memoria). El pedido aprendido es `picoMb` mas un 30 %, sin pasar de `techoMb`
   (si ya paso con eso no hace falta mas, y un pico inflado por la cache de archivos no hace
   crecer el pedido corrida a corrida). Si alguna vez murio por memoria: `techoMb` cuando paso
   con mas que eso, o el doble de `oomMb` mientras no haya pasado. Asi un pico aprendido bajo se
   corrige solo. El formato viejo (un numero por gate) se sigue leyendo. Para que un gate
   vuelva a pedir menos hay que borrar su entrada del archivo.
2. **Cuando entra.** Si `MemAvailable` del host (`/proc/meminfo`) menos `--margen-mb` (1 GB) menos
   lo que los gates que ya corren pidieron y todavia no usan (pedido - `memory.current` de su
   caja) alcanza, y hay menos de `--gates-paralelos` corriendo (default: la mitad de los nucleos).
3. **Si no entra, espera.** Cola FIFO por nodo en `<estado>/capacidad/cola/`. Un gate de
   `--pesado-mb` (3 GB) o mas siempre pasa por la cola: dos suites grandes no arrancan juntas
   salvo que la memoria alcance para las dos. Uno liviano se cuela solo si deja lugar para el
   primero de la cola. boxd avisa `en cola, posicion N (motivo)` por stderr y el latido lo
   muestra en `cola`. Pasados `--cola-max-min` (60) el gate queda rojo con causa `memoria` y un
   diagnostico. Un boxd que muere esperando no deja ticket: se limpia por pid.
4. **La caja sube a lo pedido** con `docker update` antes del gate y vuelve al techo de edicion
   al terminar. boxd confirma con `docker inspect` (`HostConfig.Memory`) que el techo quedo. Si
   el techo no quedo en lo pedido, subiendo o bajando, el gate **no corre**: queda rojo con
   causa `memoria` y el error de docker en el diagnostico (antes corria con 1,2 GB y moria sin
   decir por que, o con mas memoria de la que habia reservado en el nodo). `paso` devuelve la
   caja al techo de edicion con la traba del WI tomada: un segundo `paso` que recibe `en_curso`
   no le toca la memoria al gate que corre.
5. **El pico** sale de `memory.peak` del cgroup v2 de la caja, que es el maximo desde que
   arranco el contenedor y no el del gate: el valor crudo no se usa nunca. Si el kernel deja
   reiniciarlo (Linux 6.12, escribiendo en el archivo) se reinicia antes del gate; si no, vale
   solo cuando subio durante el gate. En cualquier otro caso vale el muestreo de
   `memory.current` cada 2 s sin la cache inactiva. Un pico pegado al techo se conserva: no se
   puede medir cuanto era cache recuperable, y lo que frena que el pedido crezca es el tope de
   `techoMb`, no descartar la medida.
6. **Si la caja murio** se sabe por `docker inspect` (`State.Status`, `State.OOMKilled`,
   `State.ExitCode`), antes y despues de cada gate. Bajo gVisor el OOM mata el contenedor
   entero y su cgroup desaparece, asi que `oom_kill` de `memory.events` no lo ve (sigue
   valiendo con runc, donde el contenedor sobrevive). Ademas, ante cualquier gate rojo, sea cual
   sea su exit y su salida, boxd lee los eventos `oom` y `die` del contenedor (`docker events
   --since --until`, que contesta y sale) y repite eventos e inspect en bucle hasta encontrar
   un `oom`, un `die` o un contenedor que no corre, o hasta agotar 5 s: docker puede publicar
   el evento despues de que el gate volvio. Un `die` es caja caida aunque el inspect no llegue
   a mostrarlo, y un `oom` o un `die` con exit 137 es causa memoria. Solo cuentan los eventos
   estrictamente posteriores (`timeNano`) al inicio de ese intento: el OOM del primer intento
   no se le atribuye al reintento. El costo: todo gate rojo tarda hasta 5 s mas en volver.
   Una caja muerta se rearranca siempre, con
   su DNS, haya reintento o no: los gates que siguen no encuentran "container is not running".
   Lo que el setup o el agente dejaron corriendo adentro no vuelve solo; boxd lo dice en el
   diagnostico. Queda en los eventos del WI (`caja: rearrancada` o `no_arranca`).

`presupuesto-mb` en 0 (el default) es la RAM fisica menos el margen; un valor fijo sigue
valiendo como override y solo se usa para validar el perfil y como total en una maquina sin
`/proc/meminfo` (la Mac). Sin `--docker` (la Mac, los tests) sigue la cuenta vieja por reservas.

La foto del nodo sale en `boxd latido --json` (`datos.capacidad`) y en `lista --metricas`
(`nodo.capacidad`). Si una caja espera en un nodo y otro nodo de la flota tiene mas de 1 GB mas
libre, el panel de `boxctl` lo avisa. boxd no mueve una caja de nodo (el worktree, la imagen y la
sesion del agente viven en el suyo): el trabajo nuevo se manda con `worker alta --nodo X`.

## Fallo legible y reintento

Un gate rojo deja en el estado del WI `fallo`: las ultimas 60 lineas de su salida sin
credenciales, exit, duracion, pico de memoria, causa y un diagnostico de una linea en castellano.

| Causa | Como se reconoce | Que hace boxd |
|---|---|---|
| `memoria` | docker dice que el contenedor murio con `OOMKilled` o exit 137, `oom_kill` del cgroup subio, el gate salio con 137, o la salida trae la linea de un runtime o del kernel (heap de node, `runtime: out of memory`, `OutOfMemoryException`, `ENOMEM`, `Out of memory: Killed process N`) | reintenta una vez con el **doble** del techo, si el doble (o lo que deje el tope del nodo) es mas que lo que ya tenia; espera en la cola si hace falta |
| `timeout` | el plazo que boxd le puso al gate vencio (lo sabe por su reloj, no por la salida): gana a `memoria` aunque ademas haya habido un OOM, y el diagnostico lo dice igual. Sin eso, un exit 124 o la marca de plazo en la salida valen solo si no hay evidencia de OOM, porque las dos las puede producir el propio gate | no reintenta |
| `red` | un errno o mensaje de red (`EAI_AGAIN`, `ECONNRESET`, `ETIMEDOUT`, "could not resolve host", NU1301) | reintenta una vez |
| `codigo` | tests rojos (jest, vitest, dotnet test, playwright, go test: se extraen los nombres), errores de compilacion o de lint | no reintenta: "Fallaron 3 tests: X, Y, Z" |
| `credencial` | 401/403 de npm o git, "Authentication failed" | no reintenta |
| `desconocida` | nada de lo anterior | no reintenta |

Lo que boxd ve desde afuera del gate (docker, el cgroup, su propio corte por plazo) va antes que
cualquier texto de la salida. Las marcas de texto son patrones con forma, no palabras sueltas:
una URL del registro de paquetes, "request to https://", "killed process" o "memory limit" en la
salida de un gate ya no lo clasifican como red ni como memoria.

**Memoria.** El diagnostico empieza con `oom (gate X, techo Y MB)` y la misma linea queda al
final de la salida del gate (`[boxd] oom (...)`), con lo que dijo docker o el cgroup. Si el techo
no puede subir (el gate ya corrio con el tope del nodo) no se reintenta, porque moriria igual:
el diagnostico dice con cuanto corrio y que opcion fija el tope. Tampoco si la caja no se pudo
rearrancar. El techo con el que murio queda en `picos.json` aunque no haya reintento (solo el
de la primera muerte de la corrida: si el reintento con el doble tambien muere, ese no se anota,
para que una rama con una fuga no haga pedir de mas a todo el repo).

**Plazo vencido.** boxd corre el gate como lider de un grupo de procesos propio adentro de la
caja y anota el grupo en `/tmp/.boxd-gate-<corrida>`. Al vencer el plazo manda SIGKILL al grupo,
como root, y espera hasta 10 s a que `ps` no muestre ninguno vivo; recien ahi corta el
`docker exec`, suelta la reserva de memoria del nodo y devuelve el control. La salida dice si lo
confirmo; si no pudo (`NO se pudo confirmar que sus procesos terminaron`), el diagnostico avisa
que puede quedar memoria tomada. Si `ps` falla adentro de la caja no se da por confirmado: no
ver procesos no es saber que terminaron. Un proceso que se salio del grupo (un demonio con `setsid`) no
lo alcanza. Un timeout no se reintenta.

**Causa desconocida.** El diagnostico suma lo que la salida si dice, sin inventar una causa: que
hay "N passed" y ningun test rojo (el exit no viene de un test), que el comando del gate avisa
que falta el reporte de tests (ese mensaje lo escribe el script del harness, no boxd), que la
caja murio sin OOM, y la primera linea con forma de error.

La salida de un gate se guarda en un buffer circular de 16 KB: boxd nunca tiene en memoria mas
que el final, que es lo que se lee de un gate rojo.

El primer fallo de memoria o de red y su reintento no suman a `fallosSeguidos`: publicar ve un
solo resultado. Codigo, credencial, desconocida, timeout, un segundo fallo de memoria o red, o
uno de memoria que no se pudo reintentar dejan `fallo.escalado = true` (no cambia la fase: el agente sigue iterando con `paso`). Cuando el gate
pasa, `fallo` se borra. Un rojo que ya estaba en la base (`baseline`) no es un fallo.

## Harness en una caja viva

El harness se copia al estado en el alta, asi que un cambio posterior no llegaba a una caja que ya
existia sin `caja baja` y `caja alta`. `boxd harness --wi ID --config ARCHIVO` lo lleva:

- Solo `cmd` y `memMb` de los gates que la caja ya tiene, por nombre. Gates nuevos o quitados,
  `hard`, `timeoutSec`, setup, reglas y destino del PR se listan como "no se toca" y siguen
  pidiendo un alta.
- Si cambia el `cmd` de un gate, su entrada de la base (`baseline`) se quita: ese rojo era del
  comando anterior y no excusa al nuevo.
- Sin `--aplicar` muestra la diferencia. Con `--aplicar` la guarda; vale desde el proximo gate.
  Queda un evento `harness` con el hash del archivo y que cambio.
- El archivo tiene que estar fuera del worktree de la caja (ahi escribe el agente; se resuelven
  symlinks). Con un gate corriendo responde `en_curso`. No aplica a un WI listo o cerrado.
- No hay rol todavia: lo puede correr cualquiera que pueda correr boxd en el nodo.

## Enfriar

`boxd enfriar --aplicar` (timer cada 5 min) para el contenedor de una caja cuando, a la vez:
no hay un gate de boxd (lock del WI, ticket corriendo o en cola), no hay procesos de trabajo en
la caja (solo init/sleep), no hay procesos en el contenedor de los agentes (`contenedor-clon`)
que nombren su worktree, la regla `EnfriarPermitido` lo deja (con la etapa recien observada en el worktree, no la
guardada) (ni gates ni publicando, ni
claude/codex/orcad vivos) y la ultima actividad (archivo tocado de la rama, fin de la ultima
corrida, ultimo evento) tiene mas de `enfriar-min` minutos (30; 0 lo apaga). Si el agente de ese
worktree se mide por debajo de 1% de CPU y tampoco escribio en ese plazo, cuenta como quieto. Si
no se puede medir la CPU, no se enfria. El worktree queda y
la RAM se libera. El estado dice `enfriada` y `enfriadaDesde`. `paso`, `preparar`, `publicar` y
`retomar` la arrancan solos (y le reescriben el DNS); si el contenedor no existe, lo dicen.

## Tiempos

`boxd tiempos` lee el estado y no lo modifica. Tres numeros:

- **Horas de caja:** suma del trabajo de cada WI. Dos cajas en la misma hora suman dos.
- **Hora reloj:** union de esos tramos. Es el rato del dia en el que al menos una caja trabajaba.
- **Paralelismo:** la diferencia. No es una hora facturable; dice cuantas cajas se pisaron.

Una sesion se corta cuando pasan mas de 30 minutos sin un evento de trabajo (el mismo plazo
que enfriar). `etapa inactiva`, `sin-cambios` y `enfriar` no alargan la sesion: son el reloj
anotando que no hubo nada. El **span** (de la primera marca a la ultima, incluyendo
`actualizado`) se imprime para verlo y no se usa: una caja abierta de noche no trabajo de noche.

El anillo guarda 50 eventos. A partir de ahora cada evento de trabajo tambien alarga `sesiones`
y `abierta`, y eso no se recorta. Un WI viejo cuyo primer evento ya no es `admitido` sale
`recortado: true`: su hora de caja es un piso, le falta el arranque. La mediana de terminados
mira solo fase `listo` o `cerrado`.

## Quemar

Cuando una caja termina de verdad, en el nodo no queda nada de ella: el trabajo es remoto.
`cerrar --docker --aplicar` confirma el merge en el tracker y quema; `quemar --wi ID` y
`quemar --cerradas` lo hacen a mano, y sin `--aplicar` solo listan. Nada detecta solo que el PR
de una caja `listo` se mergeo: alguien (o un timer futuro) corre `cerrar --salida ejecutar
--docker --aplicar`; sin `--salida ejecutar` no se lee el tracker y `cerrar` responde `sin_pr`.

Se borra: el contenedor `box-<id>` con sus volumenes anonimos, el worktree (el directorio entero,
con `node_modules` y `.caja/`; en una caja de modelo viejo, antes `git worktree remove --force`
como el dueño, y la rama local en el clon), el repo de boxd del WI (`<estado-dir>/repos/<id>.git`)
y `_capturas/<id>` del workspace. En una caja de clon propio, "publicado" se verifica contra la
rama de salida del estado en el remoto, que es a donde empujo boxd. Antes de autorizar el borrado
mira tambien el indice de la caja contra su commit: lo que esta solo en stage (un submodulo
incluido) es trabajo sin publicar (`cambios_sin_publicar`). Falla cerrado: un worktree sin `.git`
y con archivos no se borra (`git`). "Publicado" se prueba contra el remoto real (`ls-remote` a la
URL del harness: la punta de la rama, o estar contenido en la punta de `prTarget`) o con el
commit mergeado que confirmo el tracker; los `refs/remotes` del clon no prueban nada. La entrada del worktree y la rama local de un clon de modelo
viejo se borran editando archivos, confinado al clon del inventario. Esa es la lista cerrada de restos fuera del
worktree (`restosConocidos` en `quemar.go`): boxd no crea nada mas por WI afuera (sus reportes y
evidencia van a `<worktree>/.caja/`). Cualquier otra entrada de la raiz del workspace con el id
como palabra en el nombre (`descripcion-<id>.md`, `e2e-<id>`, `<repo>-<id>.bundle`) **no se
borra**: sale en `restosNoReconocidos` para que una persona decida. Sin `WORKSPACE` en `box.env`
(o con una `raiz-worktrees` que no sea `WORKSPACE/wt`) no se mira nada fuera del worktree. Si el worktree
ya no estaba, igual se borra la rama del WI en `<workspace>/<tracker.repo>`, con la misma
verificacion de publicada (`cerrar` anota el commit que confirmo el tracker). El estado queda
como lapida: `id`, `fase`, `pr`, `quemada`, `quemadaTs` y un evento.

No se borra nada (y queda `quemaBloqueada` con el motivo) si: falta la raiz de los worktrees
(`raiz-worktrees`, o `WORKSPACE/wt` de `/etc/agent-box/box.env`), el worktree no es hijo directo
de esa raiz, otro WI vivo usa el mismo worktree, hay archivos sin commitear, o el HEAD no esta
publicado (no es el commit mergeado que confirmo el tracker, no esta en ninguna rama remota
conocida y `ls-remote` no lo ve).

## Panel

`boxctl panel` (y `boxctl panel --servir`) lee dos fuentes y no escribe nada: la herramienta
que abre las sesiones (repo, rama, estado, terminales, seguimiento) y el directorio de estado
de boxd (fase, etapa, repo, ultimo gate, lo que falta). `boxctl nodos` muestra la capacidad de
cada nodo. Formato en [contrato.md](contrato.md).

El panel ordena cada caja en una de cuatro columnas, y de cada una sale sola:

| Columna | Entra | Sale |
|---|---|---|
| En la caja | `admitido`, `trabajando`, `frenado`, `escalado` | `publicar` verde |
| Listas para QA | `listo` con PR abierto | el PR se mergea o se abandona |
| Deploy | PR mergeado | sano en prod, o "archivar" |
| Archivo | sano en prod, PR abandonado, o archivada a mano (solo en el panel) | "restaurar" |

**Que hace ahora** (actividad), de mas a menos urgente: escalada o frenada; espera tu respuesta
en Orca; corriendo un gate; procesando (CPU de la caja >= 15 %); editando (archivos tocados hace
menos de 10 min); quieta; estancada (45 min sin archivos ni CPU); caja apagada (sin contenedor).

**Veredicto de shipeo** de una caja lista: `shipear` solo si los cinco chips estan en verde.
- Gates: la corrida de `publicar`, todos verdes. Un gate verde con exit distinto de cero (fallos
  que ya estaban en la base) se muestra ambar.
- E2E: el reporte `.caja/e2e.json` leido del worktree (jest, Playwright o el resumen `pasos`):
  al menos uno pasa, ninguno falla, y no es anterior a la corrida de salida.
- AC: los criterios del campo `AcceptanceCriteria` del WI, uno por `<li>` (o por linea),
  numerados AC1..ACn si el texto no trae su id. Cubierto = un test e2e que paso cita ese id en
  su titulo. Lo verifica el programa contra el reporte; no lo declara el agente.
- Revision: veredicto aprobado sobre el mismo commit que tiene el PR (`lastMergeSourceCommit`).
- PR: abierto, no borrador, sin pedido de cambios.

Algo sin leer nunca cuenta como verde: queda `incompleta`.

**Galeria de evidencias**: lo que la caja deja en `.caja/evidencia/` del worktree (imagenes,
videos, trazas, texto), hasta dos niveles de carpetas. El id del criterio en el nombre
(`AC2-reintentar.png`) la asocia al AC. Se lee por ssh de solo lectura, a demanda.
Con `reglas.informe`, `publicar` escribe `.caja/informe.html`: un tablero de una pantalla
(PRs a la izquierda, captura al centro, nota y gates a la derecha). El mismo `feature` junta
varios work items; cada uno conserva su evidencia. Sin ese HTML de esta corrida el veredicto no es
`shipear` y `boxctl aprobar` no vota. El archivo no aprueba el PR.

**Seguidor de deploy** (`boxctl deploy`, y la columna Deploy del panel): por cada caja publicada
con PR mergeado, en cada ambiente de `~/.config/agent-box/despliegue.json`
([ejemplo](../config/despliegue.json.example)):

1. imagen: el primer commit del repo de infra `Update <x> image to <ref>:<build>` posterior al
   merge (a `qa`; para prod, al primer PR `qa -> main` completado despues). Es inferido por
   orden temporal: el build no lleva el SHA. Sin imagen a los 20 minutos del merge, alerta
   (el CI o el registro de imagenes).
2. Argo: la app corre ese build o uno posterior, y el Deployment del servicio esta
   Synced/Healthy. Dos builds conviviendo o un Deployment Degraded es alerta.
3. Tarjeta: si el cambio esta sano en un ambiente y el campo de ambiente del WI dice uno
   anterior, lo propone; con `boxctl deploy --aplicar` lo adelanta. Si la tarjeta dice un ambiente
   al que el cambio no llego sano, avisa. El campo, el orden de sus valores y el valor de qa y de
   prod se configuran por tipo de WI en `ambienteWI` de `despliegue.json`; sin esa clave la
   tarjeta no se compara (el panel dice "ambiente sin configurar"). Nunca sincroniza Argo ni toca
   el repo de infra.

## Lo que falta o no esta implementado

- **Los gates corren sobre archivos que la caja puede cambiar.** `publicar` fija el commit, se niega
  con archivos versionados sin commitear y al final recomprueba `HEAD`. Un archivo cambiado y
  devuelto a su contenido durante la corrida, o uno sin trackear que influya en un gate, no se ve.
  Se cierra corriendolos en un contenedor nuevo sobre un checkout del commit fijado.
- `testsConCodigo` mide contra el commit del alta: si la rama trajo commits de `prTarget`
  posteriores, sus archivos entran en la cuenta.
- Que `publicar` frene por un criterio sin test cuando el harness no prende `reglas.planE2E`
  (con la regla lo exige; sin ella el panel lo muestra y el reloj no),
  y fijar los viajes del catalogo (`PinCatalogo` existe como funcion, no esta expuesta en el CLI).
- Probar que el build que corre contiene el merge con el SHA (hoy es inferido por orden temporal).
- Enrutar automaticamente las sesiones que traen un WI hacia su caja (`orca-agent-shell` no lo
  hace: la caja de un WI se agrega a mano como un host SSH mas).
- Imagen de la caja sin `gh` logueado ni sudo, y token de solo contents adentro.
- Jueces LLM como veto adicional. El reloj es el comando con exit code; los jueces podrian
  sumarse despues sin ser la cerradura.
- El proveedor `github` tiene tests de los comandos que arma, pero nunca se corrio contra GitHub.
- Tras rearrancar una caja que murio por memoria, volver a levantar lo que el setup dejo
  corriendo adentro: el harness no declara servicios, asi que boxd no sabe que levantar. Hoy
  restaura el DNS y lo avisa en el diagnostico.
- Matar al vencer el plazo lo que se salio del grupo de procesos del gate.
- `harness` y `destrabar` sin rol: cualquiera que corra boxd en el nodo los puede usar.
