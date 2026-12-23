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
 │ 3. cada acción contra el mandato → rechazar / pedir OK / ejecutar │
 │ 4. auditoría antes de ejecutar; aviso si hace falta una persona   │
 └───────────────────────────────────────────────────────────────────┘
```

De eso salen tres propiedades:

- **En reposo no gasta RAM ni CPU.** Veinte agentes dormidos son veinte archivos.
- **No se degrada.** No hay fugas de memoria ni procesos huérfanos que se acumulen durante semanas.
- **El agente no actúa: propone.** No tiene credenciales ni una red por donde usarlas. Es la misma
  regla que ya vale para los PR.

## Mandato

Un archivo JSON que escribe el operador, fuera del alcance del agente. `boxd` lo copia al nacer y
guarda su hash. Cambiarlo es dar de alta otro agente.

| Parte | Qué fija |
|---|---|
| `proposito`, `duenio` | Para qué existe y quién responde por él |
| `venceEn` | Fecha de muerte, obligatoria. No hay agentes eternos: se renuevan |
| `cadenciaMin` | Cada cuánto despierta aunque no haya eventos |
| `turno` | Imagen, comando, plazo, RAM, CPU, procesos |
| `topes` | Turnos por día, acciones por turno y por día, fallos seguidos |
| `acciones` | Lista cerrada. Cada tipo con su `modo`, su tope diario, sus campos permitidos y cuáles la identifican |

`modo` de una acción: `ensayo` (se anota y no sale), `aprobar` (espera a una persona) o `auto`.

## Límites

| Riesgo | Freno | Dónde se aplica |
|---|---|---|
| RAM del nodo | Techo por turno, sin swap; entra por la misma cola que los gates, por memoria real | `docker run`, `Nodo.Admitir` |
| CPU y procesos | `--cpus` y `--pids-limit` obligatorios | `docker run` |
| Disco | Raíz de solo lectura, `/tmp` en memoria con tamaño fijo, ningún directorio del host montado | `docker run` |
| Salida enorme | `boxd` lee hasta un tope y mata el turno | lector de stdout |
| Turno colgado | Plazo; después se borra el contenedor por nombre | `boxd` |
| Tormenta de eventos | Cola con tope de cantidad y tamaño, duplicados descartados | alta del evento |
| Muchos agentes a la vez | Un turno por agente y un tope de turnos por nodo | trabas de archivo |
| Bucle de fallos | A los N fallos seguidos queda `frenado` hasta que una persona lo reanude | estado |
| Gasto de modelo | Medido y cortado por un proxy en el host (parte 2) | fuera de la caja |

Los agentes ceden ante el trabajo de las personas: si no hay lugar, el turno se saltea y se reintenta
en el próximo tic. No espera ocupando un lugar en la cola.

## Acciones

El turno contesta una lista de acciones. Para `boxd` eso es un dato que no es de confianza:

1. El tipo tiene que estar en el mandato, y sus campos tienen que ser los declarados.
2. `boxd` calcula una clave con el tipo y los campos que la identifican (`identidad` en el mandato).
   La misma clave no sale dos veces, aunque el turno se repita. No la elige el agente: si no, le
   alcanzaría con cambiarla para repetir. Una acción que quedó empezada y sin confirmar por una
   caída no se reintenta sola: la mira una persona.
3. Si pasa un tope, se rechaza y se anota.
4. Si es `aprobar`, queda esperando con su contenido exacto. Lo que se aprueba es ese contenido (por
   hash), no "la acción 7".

Una instrucción maliciosa metida en un ticket puede convencer al agente. No puede darle un tipo de
acción que el mandato no tiene, ni subirle un tope.

## Auditoría

Un archivo por agente, solo se agrega, encadenado: cada línea lleva el hash de la anterior, así que
borrar o cambiar una del medio se nota (`boxd agente auditoria`). Se escribe **antes** de ejecutar; si
no se puede escribir, no se ejecuta. Guarda el evento que lo despertó, cada decisión de `boxd` con su
motivo, quién aprobó y el resultado.

La cadena detecta una edición, no a alguien con root que reescriba el archivo entero. Para eso hay
que mandar el último hash a otro lado (parte 3).

## Avisos a la persona

| Nivel | Cuándo | Cómo |
|---|---|---|
| Decisión | Una acción espera OK | En el momento, una vez por acción |
| Problema | Quedó frenado, llegó a un tope, está por vencer | En el momento, una vez por causa |
| Resumen | Qué hizo | Una vez por día |

Con tope diario de avisos. Lo que falta también avisa: si un agente debía despertar y no despertó, el
nodo lo informa como `atrasado`.

## Cómo se usa

`make demo-agente` lo muestra entero con Docker real. Hay un mandato de ejemplo en
[`examples/mandato.agente.json`](../examples/mandato.agente.json) (hay que ponerle un `venceEn`
vigente).

```
boxd --aplicar agente alta --id triage --mandato mandato.json
boxd agente evento --id triage --clave ticket-123 --archivo evento.json
boxd --docker --aplicar agente turno --id triage     # uno ahora
boxd --docker --aplicar agente tic                   # todos los que tocan
boxd agente lista
boxd agente estado --id triage                       # trae --accion y --hash de lo que espera OK
boxd agente aprobar  --id triage --accion CLAVE --hash H --quien NOMBRE
boxd agente rechazar --id triage --accion CLAVE --hash H --quien NOMBRE
boxd agente frenar   --id triage --motivo "por qué"
boxd agente reanudar --id triage --quien NOMBRE
boxd agente auditoria --id triage                    # verifica la cadena
boxd --aplicar agente baja --id triage
```

`alta`, `turno`, `tic` y `baja` sin `--aplicar` no hacen nada. `evento`, `frenar`, `reanudar`,
`aprobar` y `rechazar` actúan directo.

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
| `topes.avisosPorDia` | 100 |
| `acciones` (cada una con `porDia`) | 20 tipos, 20 campos, `porDia` 1000 |

`turno.cmd` son los argumentos del contenedor: si la imagen declara `ENTRYPOINT`, se agregan a él.
La imagen conviene tenerla bajada: si no, la descarga cuenta dentro del plazo del primer turno.

### Lo que ve el turno

Por stdin:

```json
{"agente": "triage", "turno": 4, "proposito": "...",
 "evento": {"clave": "ticket-123", "datos": {}},
 "acciones": [{"tipo": "comentar", "campos": ["ticket", "texto"]}],
 "ultimas": [{"tipo": "comentar", "campos": {}, "estado": "simulada"}]}
```

`evento` es `null` si despertó por la cadencia. `datos` es el JSON del archivo del evento, o su texto
como cadena. Por stdout contesta `{"resumen": "...", "acciones": [{"tipo": "...", "campos": {}}]}`,
las dos claves obligatorias y hasta 256 KB.

El contenedor corre como `65534`, sin red, sin montajes, sin variables de entorno, con la raíz de
solo lectura y `/tmp` en memoria.

### Estados y códigos

`turno` contesta por qué no corrió: `baja`, `vencido`, `frenado`, `mandato_alterado`, `ocupado`
(ya corre un turno de ese agente), `tope_turnos`, `nodo_ocupado`, `sin_lugar` (memoria, CPU o
gates en cola), `no_entra` o `auditoria`. Si corrió mal: `plazo`, `salida_excedida`,
`salida_error` o `salida_invalida`. Cada acción rechazada lleva `tipo_no_declarado`,
`campo_no_declarado`, `campo_faltante`, `campo_grande` (más de 4 KB), `repetida`, `tope_turno`,
`tope_dia`, `tope_tipo` o `persona`.

Un evento sale de la cola cuando su turno termina bien. Al tercer intento fallido pasa a
`apartados/`. La clave de un evento se recuerda entre las últimas 5000. Frenado, el agente sigue
encolando eventos; vencido o dado de baja, no. Un id usado no se vuelve a usar, ni tras la baja.

Una acción repetida no consume tope. Las rechazadas por tope o por el mandato se pueden volver a
proponer; la que rechazó una persona, no. De cada turno se miran hasta 100 propuestas.

### Si la auditoría se rompe

Si la última línea está cortada o cambiada, o faltan líneas al final, el agente queda frenado
(`auditoria_rota`) y ningún verbo escribe nada más. No se repara solo ni lo levanta `reanudar`:
una persona restaura `<estado-dir>/agentes/<id>/auditoria.jsonl` (o borra la línea a medio escribir
que dejó una caída) y después `reanudar`. El freno es lo único que `boxd` escribe sin auditar.
`boxd agente auditoria` además recorre la cadena entera y encuentra ediciones en el medio.

### Avisos

`aviso-cmd` recibe `{"agente", "duenio", "nivel", "causa", "texto", "ts"}`; `nivel` es `decision`,
`problema` o `resumen`. Cada causa sale una vez, hasta `avisosPorDia` por día UTC; el último lugar
se usa para decir que se llegó al tope. Si el comando falla o tarda más de 10 s queda en la auditoría
y se reintenta en el próximo tic, dentro del mismo tope. "Por vencer" son 72 horas antes. El resumen
es del último día con actividad.

### Límites de esta versión

- La auditoría y el estado los protege el permiso del directorio (`0700`/`0600`), no una firma: ver
  [Auditoría](#auditoría).
- `frenar` no mata un turno que ya está corriendo: descarta lo que conteste. `baja --docker` sí lo
  corta.
- Si `boxd` muere durante un turno, el contenedor puede seguir hasta la pasada siguiente, que lo
  borra y cuenta el turno como fallido.
- Los agentes entran por la memoria real y no pasan delante de un gate en cola, pero un turno que ya
  corre ocupa uno de los lugares de `gates-paralelos` hasta que termina.
- `tic` espera a sus turnos: con turnos largos, los demás agentes esperan al tic siguiente.

## Qué no entra en la primera versión

- **Memoria propia del agente entre turnos.** Una instrucción maliciosa que entre ahí vuelve en cada
  turno. Lo que el agente necesite recordar se lo da `boxd` (qué propuso y qué pasó).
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
