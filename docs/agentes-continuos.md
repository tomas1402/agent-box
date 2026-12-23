# Agentes continuos: diseño

> **Estado: parte 1 implementada (simulación).** Ninguna acción sale a otro sistema: termina en
> `simulada`. El uso está en [Cómo se usa](#cómo-se-usa).

Una caja de work item nace con un ticket y muere con su PR. Un **agente continuo** no tiene PR: vive
semanas, reacciona a eventos y decide acciones sobre otros sistemas. Este documento dice cómo hacerlo
sin que pueda agotar el nodo, gastar sin tope, salirse de su mandato o fallar callado.

## La idea central

**Lo continuo es el agente, no el proceso.** Entre un evento y otro no hay nada corriendo: queda su
estado en el host. Cada vez que hay algo para hacer, `boxd` corre un **turno**: un contenedor nuevo,
con plazo y techos, que recibe los eventos, contesta qué quiere hacer y se borra.

```
 evento (reloj, comando, después webhook)
        │
        ▼
 ┌─ boxd, en el host ───────────────────────────────────────────────┐
 │ 1. ¿vive? ¿tiene presupuesto? ¿entra en el nodo?   no → no corre  │
 │ 2. turno: contenedor descartable ── stdin: evento                 │
 │                                  └─ stdout: acciones propuestas   │
 │ 3. cada acción contra el mandato → rechazar / pedir OK / simular  │
 │ 4. auditoría antes de cada cambio; aviso si hace falta persona    │
 └───────────────────────────────────────────────────────────────────┘
```

De eso salen tres propiedades:

- **En reposo no gasta RAM ni CPU.** Veinte agentes dormidos son veinte archivos.
- **No se degrada.** No hay fugas de memoria ni procesos huérfanos que se acumulen durante semanas.
- **El agente no actúa: propone.** No tiene credenciales ni una red por donde usarlas. Es la misma
  regla que ya vale para los PR.

## Mandato

Un archivo JSON que escribe el operador, fuera del alcance del agente. `boxd` lo copia al nacer y
guarda su hash; si la copia cambia, el agente queda frenado. Cambiarlo es dar de alta otro agente.

| Parte | Qué fija |
|---|---|
| `proposito`, `duenio` | Para qué existe y quién responde por él |
| `venceEn` | Fecha de muerte, obligatoria. No hay agentes eternos: se renuevan |
| `cadenciaMin` | Cada cuánto despierta aunque no haya eventos |
| `turno` | Imagen, comando, plazo, RAM, CPU, procesos |
| `topes` | Turnos, acciones y avisos por día, fallos seguidos, rechazos por día, eventos en cola |
| `acciones` | Lista cerrada. Cada tipo con su `modo`, su tope diario, sus campos permitidos y cuáles la identifican |

`modo` de una acción: `ensayo` y `auto` la anotan como `simulada`; `aprobar` espera a una persona y,
aprobada, también queda `simulada`. En esta versión **nada sale a otro sistema**.

## Límites

| Riesgo | Freno | Dónde se aplica |
|---|---|---|
| RAM del nodo | Techo por turno, sin swap; entra solo si alcanza la memoria real | `docker run`, `Nodo.Admitir` |
| CPU y procesos | `--cpus` y `--pids-limit` obligatorios; `--cpu-shares` bajo, para que los gates vayan primero | `docker run` |
| Disco del contenedor | Raíz de solo lectura, `/tmp` en memoria con tamaño fijo, sin montajes, imágenes con `VOLUME` rechazadas | `docker run`, alta |
| Imagen cambiada | El alta fija el Id local; los turnos corren ese Id con `--pull never` | alta, `docker run` |
| Salida enorme | `boxd` lee hasta un tope y mata el turno | lector de stdout |
| Turno colgado | Plazo; después se borra el contenedor por nombre | `boxd` |
| Contenedor huérfano | `tic` borra los de agentes sin turno vivo, también de baja, frenados o vencidos | `tic` |
| Tormenta de eventos | Cola con tope; datos de hasta 64 KB ya guardados y 32 niveles; duplicados descartados | alta del evento |
| Muchos agentes a la vez | Un turno por agente y `agentes-paralelos` por nodo | trabas de archivo |
| Decisiones que nadie mira | Con 100 esperando OK, las nuevas se rechazan (`tope_pendientes`) y se avisa | estado |
| Bucle de fallos | A los N fallos seguidos queda `frenado` hasta que una persona lo reanude | estado |
| Propuestas fuera del mandato | A las `rechazosPorDia` queda `frenado` (`rechazos`) | estado |
| Reloj que retrocede | Los contadores solo avanzan de día; más de 5 min atrás, no corre (`reloj_atras`) | estado |
| Registros sin fin | Lo que se puede repetir se audita 20 veces por día y después se cuenta; las acciones resueltas se podan | estado |
| Gasto de modelo | Todavía no hay modelo (parte 2: lo mide y lo corta un proxy en el host) | fuera de la caja |

Los agentes ceden ante el trabajo de las personas: si no hay memoria o hay un gate esperando, el
turno se saltea y se reintenta en el próximo tic, sin hacer cola. Un turno no ocupa un lugar de
`gates-paralelos`, pero la memoria que reservó sí cuenta para los gates.

## Acciones

El turno contesta una lista de acciones. Para `boxd` eso es un dato que no es de confianza:

1. El tipo tiene que estar en el mandato, y sus campos tienen que ser exactamente los declarados.
2. No se admiten caracteres de control ni de formato (incluidos los que cambian el sentido del texto
   en pantalla), salvo tab y salto de línea; ni un valor que parezca una credencial. Así lo que una
   persona ve es lo que aprueba: nada se tapa ni se recorta.
3. `boxd` calcula una clave con el tipo y los campos que la identifican (`identidad` en el mandato).
   La misma clave no se acepta dos veces, aunque el turno se repita. No la elige el agente.
4. Si pasa un tope, se rechaza y se anota.
5. Si es `aprobar`, queda esperando con su contenido exacto. Lo que se aprueba es ese contenido (por
   hash), no "la acción 7". No se aprueba con el agente frenado, vencido o de baja.

Una instrucción maliciosa metida en un ticket puede convencer al agente. No puede darle un tipo de
acción que el mandato no tiene, ni subirle un tope.

## Auditoría

Un archivo por agente, solo se agrega, encadenado: cada línea lleva el hash de la anterior, así que
borrar o cambiar una del medio se nota (`boxd agente auditoria`). Cada cambio se escribe ahí
**antes** de hacerse; si no se puede escribir, no se hace. Guarda el evento que despertó el turno,
cada acción con su motivo, quién aprobó y por qué no corrió (cuando la causa cambia).

Se escribe sin línea propia: el freno por auditoría rota, que solo restringe; la contabilidad de los
avisos (cupo, intentos, lo que espera salir); y los contadores de lo que ya se auditó 20 veces ese
día.

La cadena detecta una edición, no a alguien con root que reescriba el archivo entero. Para eso hay
que mandar el último hash a otro lado (parte 3).

## Avisos a la persona

| Nivel | Cuándo | Cupo diario |
|---|---|---|
| `decision` | Una acción espera OK | `avisosPorDia` |
| `problema` | Frenado, llegó a un tope, evento apartado, por vencer, atrasado, reloj atrás, auditoría | `avisosPorDia` |
| `resumen` | Qué hizo el último día con actividad | 1 |

Una causa se da por avisada recién cuando el envío salió bien; si falla se reintenta, como mucho una
vez por minuto. Los de auditoría rota o no escribible salen aunque no se pueda guardar el estado, y
entonces pueden repetirse, uno por tic. Si un envío falla, esa pasada no intenta los demás: quedan
para la siguiente. Sin `aviso-cmd` no sale ninguno.

Lo que falta también avisa: un agente que debía despertar y no despertó figura `atrasado`; y si el
`tic` deja de correr, el vigía del nodo (`boxctl gc --alcance memoria`) avisa `agentes-detenidos`
por `ALERTA_CMD`, y `boxctl estado` lo suma a sus alertas.

## Cómo se usa

`make demo-agente` lo muestra entero con Docker real. Hay un mandato de ejemplo en
[`examples/mandato.agente.json`](../examples/mandato.agente.json) (hay que ponerle un `venceEn`
vigente).

```
boxd --docker --aplicar agente alta --id triage --mandato mandato.json
boxd agente evento --id triage --clave ticket-123 --archivo evento.json
boxd --docker --aplicar agente turno --id triage     # uno ahora
boxd --docker --aplicar agente tic                   # todos los que tocan
boxd agente lista
boxd agente estado --id triage                       # trae --accion y --hash de lo que espera OK
boxd agente aprobar  --id triage --accion CLAVE --hash H --quien NOMBRE
boxd agente rechazar --id triage --accion CLAVE --hash H --quien NOMBRE
boxd agente frenar   --id triage --motivo "por qué"
boxd agente reanudar --id triage --quien NOMBRE
boxd agente auditoria --id triage --ultimas 20       # verifica la cadena entera; muestra 20
boxd --docker --aplicar agente baja --id triage
```

`alta`, `turno`, `tic` y `baja` sin `--aplicar` no hacen nada. `evento`, `frenar`, `reanudar`,
`aprobar` y `rechazar` actúan directo. `alta` y `baja` con `--aplicar` exigen `--docker`: el alta
inspecciona la imagen, que ya tiene que estar en el nodo, y la baja corta sus contenedores.

Opciones generales (también en `boxd.conf`): `agentes-paralelos` (turnos a la vez en el nodo, 1),
`aviso-cmd` (ejecutable que recibe el aviso en JSON por stdin) y `runtime`. **Sin `aviso-cmd` no
sale ningún aviso.**

El timer `agent-box-agentes.timer` corre `agente tic` cada minuto. `install.sh` copia las unidades
pero no lo prende: `systemctl enable --now agent-box-agentes.timer`. Con el timer, `estado-dir` y lo
demás salen de `/etc/agent-box/boxd.conf`.

### El mandato

Todo campo es obligatorio salvo aclaración, un campo desconocido es un error y los topes van desde 1:

| Campo | Máximo |
|---|---|
| `venceEn` (RFC3339) | 90 días |
| `cadenciaMin` | 10080 |
| `turno.timeoutSec` | 1800 |
| `turno.memMb` (mínimo 16) | 8192 |
| `turno.cpus` (admite decimales, mínimo 0.01) | 16 |
| `turno.pids` / `turno.tmpMb` | 1024 / 1024 |
| `topes.turnosPorDia` | 1440 |
| `topes.accionesPorTurno` / `accionesPorDia` | 50 / 1000 |
| `topes.fallosSeguidos` | 20 |
| `topes.eventosEnCola` | 1000 |
| `topes.avisosPorDia` (por nivel) | 100 |
| `topes.rechazosPorDia` | 1000 |
| `acciones` (cada una con `porDia`) | 20 tipos, 20 campos, `porDia` 1000 |

`turno.cmd` son los argumentos del contenedor: si la imagen declara `ENTRYPOINT`, se agregan a él.
`boxd` no baja imágenes. Si la del alta se borra del nodo (por ejemplo por una limpieza), los turnos
fallan con `imagen_ausente`: no gastan intentos del evento, pero suman a `fallosSeguidos`.

### Lo que ve el turno

Por stdin:

```json
{"agente": "triage", "turno": 4, "proposito": "...",
 "evento": {"clave": "ticket-123", "datos": {}},
 "acciones": [{"tipo": "comentar", "campos": ["ticket", "texto"]}],
 "ultimas": [{"tipo": "comentar", "clave": "...", "campos": {"ticket": "123"}, "estado": "simulada"}],
 "rechazadasPorMandato": 0}
```

`evento` es `null` si despertó por la cadencia. `datos` es el JSON del archivo del evento, o su texto
como cadena. `ultimas` trae solo lo que entró en el mandato, y de cada una los campos de identidad
recortados a 100 caracteres; lo que no entró se cuenta en `rechazadasPorMandato` (el día de hoy).
Por stdout contesta `{"resumen": "...", "acciones": [{"tipo": "...", "campos": {}}]}`,
las dos claves obligatorias y hasta 256 KB.

El contenedor corre como `65534`, sin red, sin montajes, sin variables de entorno, con la raíz de
solo lectura y `/tmp` en memoria.

### Estados y códigos

`turno` contesta por qué no corrió: `baja`, `vencido`, `frenado`, `mandato_alterado`, `reloj_atras`,
`ocupado` (ya corre un turno de ese agente), `tope_turnos`, `nodo_ocupado`, `sin_lugar` (memoria o
gates en cola), `no_entra`, `auditoria`, o una causa del nodo: `docker`, `imagen_ausente`. Si corrió
mal: `plazo`, `salida_excedida`, `salida_error`, `salida_invalida` o `infra_docker`. Cada acción
rechazada lleva `caracter_de_control`, `tipo_no_declarado`, `campo_no_declarado`, `campo_faltante`,
`campo_grande` (más de 4 KB), `parece_credencial`, `repetida`, `tope_turno`, `tope_dia`,
`tope_tipo` o `persona`. Las seis primeras cuentan para `rechazosPorDia`.

Un evento sale de la cola cuando su turno termina bien. Al tercer intento fallido por culpa del
agente pasa a `apartados/`. La clave de un evento se recuerda entre las últimas 5000. Frenado, el
agente sigue encolando eventos; vencido o dado de baja, no. Un id usado no se vuelve a usar, ni tras
la baja.

Una acción repetida no consume tope. Las rechazadas por tope o por el mandato se pueden volver a
proponer; la que rechazó una persona, no. De cada turno se miran hasta 100 propuestas. Las resueltas
de más de 90 días, o las que pasan de 5000, salen de `acciones.json` y queda su clave en
`repetidas.txt`.

`reanudar` levanta un freno, pone en cero la cuenta de rechazos y, si el agente estaba en
`reloj_atras`, acepta el reloj actual sin devolver el presupuesto del día.

### Si la auditoría se rompe

Si la última línea está cortada o cambiada, o faltan líneas al final, el agente queda frenado
(`auditoria_rota`) y ningún verbo escribe nada más. No se repara solo ni lo levanta `reanudar`:
una persona restaura `<estado-dir>/agentes/<id>/auditoria.jsonl` (o borra la línea a medio escribir
que dejó una caída) y después `reanudar`.
`boxd agente auditoria` además recorre la cadena entera y encuentra ediciones en el medio.

### Avisos

`aviso-cmd` recibe `{"agente", "duenio", "nivel", "causa", "texto", "ts"}`. El último lugar del cupo
de cada nivel se usa para decir que se llegó al tope. Un comando que falla o tarda más de 10 s queda
en la auditoría (una vez por causa y por día) y no gasta cupo. "Por vencer" son 72 horas antes. Lo
que espera salir se descarta a las 48 horas; lo que siga pasando se vuelve a encolar.

### Si algo se cae

Una caída entre los pasos de un evento (preparado, auditado, encolado; o atendido y sin borrar) se
completa o se descarta en la pasada siguiente. Un turno interrumpido cuenta como fallido y consumido,
y su evento vuelve a intentarse: las acciones ya aceptadas salen como `repetida`.

### Límites de esta versión

- La auditoría y el estado los protege el permiso del directorio (`0700`/`0600`), no una firma: ver
  [Auditoría](#auditoría).
- `frenar` no mata un turno que ya está corriendo: descarta lo que conteste. `baja` sí lo corta.
- Si `boxd` muere durante un turno, el contenedor puede seguir hasta la pasada siguiente, que lo
  borra y cuenta el turno como fallido.
- El disco que usan la cola, la auditoría y el estado en el host no tiene un techo propio.
- El aviso `agentes-detenidos` mira el `estado-dir` de `/etc/agent-box/boxd.conf`.
- `tic` espera a sus turnos: con turnos largos, los demás agentes esperan al tic siguiente.

## Qué no entra en la primera versión

- **Acciones reales.** Todo termina en `simulada`.
- **Memoria propia del agente entre turnos.** Una instrucción maliciosa que entre ahí vuelve en cada
  turno. Lo que recibe es qué propuso y qué pasó, sin su texto libre.
- **Acciones irreversibles** (borrar, cerrar, pagar, mergear).
- **Webhooks**, que abren un puerto en el host. Se empieza con el reloj y con `boxd agente evento`.
- **Agentes que crean agentes** o que cambian su mandato.
- **Un modelo como freno.** El freno es un programa con un número.

## Por qué no es una caja de work item

Una caja que vive siempre choca con lo que hay: `enfriar` la pararía por quieta, `quemar` y `cerrar`
piden un PR mergeado, y la etiqueta `agent-box.wi` la contaría como trabajo en curso. Por eso el
turno usa otra etiqueta (`agent-box.agente`), otro directorio de estado, y ningún proceso de vida
larga: `boxd` sigue sin ser un servicio y el actualizador puede cambiarlo entre dos tics.

## Partes

1. **Simulación.** Mandato, turno aislado, eventos por reloj y por comando, topes, aprobación,
   auditoría y frenos. Todo termina en `simulada`. Sin red.
2. **Modelo.** Proxy en el host: la caja habla solo con él; pone la credencial, cuenta el gasto y corta.
3. **Primera acción real**, de bajo riesgo y reversible, con aprobación. Webhooks y panel.
   Requisito: la acción queda marcada como empezada antes de salir, y una empezada y sin confirmar
   por una caída no se reintenta sola: la tiene que mirar una persona.
