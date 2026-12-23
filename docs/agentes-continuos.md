# Agentes continuos: diseño

> **Estado: borrador.** La primera parte (abajo) solo simula: ninguna acción sale a otro sistema.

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
