"""Shipeo y despliegue: lo que el panel necesita para decidir de un vistazo.

Tres preguntas por caja, y cada respuesta sale de un dato que verifica un programa,
nunca de lo que declara el agente:

1. Que esta haciendo (actividad): archivos, gate en curso, CPU de la caja y fase.
2. Si se puede shipear (veredicto): gates de `publicar`, evidencia e2e leida del
   reporte, criterios de aceptacion del WI citados por tests que pasaron, y revision
   aprobada sobre el mismo commit que tiene el PR.
3. Donde llego (despliegue): PR mergeado -> commit de imagen en el repo de infra ->
   Argo sincronizado y sano -> ambiente de la tarjeta.

Todo lo de este modulo es solo lectura, salvo `mover_env_tarjeta`, que no hace nada
sin `aplicar=True`.
"""
from __future__ import annotations

import datetime as _dt
import html
import json
import re
import shlex
import subprocess
import threading
import time
from pathlib import Path

# ----------------------------------------------------------------- utilidades


def _ts(s: str | None) -> _dt.datetime | None:
    if not s:
        return None
    try:
        d = _dt.datetime.fromisoformat(str(s).replace("Z", "+00:00"))
    except ValueError:
        return None
    return d if d.tzinfo else d.astimezone()


def _ahora() -> _dt.datetime:
    return _dt.datetime.now().astimezone()


def _minutos(desde: str | None, ahora: _dt.datetime | None = None) -> float | None:
    d = _ts(desde)
    if not d:
        return None
    return ((ahora or _ahora()) - d).total_seconds() / 60.0


def _run(cmd: list[str], timeout: int = 40) -> tuple[int, str, str]:
    try:
        r = subprocess.run(cmd, capture_output=True, text=True, timeout=timeout)
        return r.returncode, r.stdout, r.stderr
    except FileNotFoundError:
        return 127, "", f"no esta instalado: {cmd[0]}"
    except subprocess.TimeoutExpired:
        return 124, "", f"timeout ({timeout}s)"


def _motivo(err: str) -> str:
    lineas = [l.strip() for l in (err or "").splitlines() if l.strip()]
    m = re.sub(r"(?i)(bearer|token|pat|password)[=: ]+\S+", r"\1 ***", lineas[-1] if lineas else "sin detalle")
    return m[:120]


# ------------------------------------------------- criterios de aceptacion (AC)

_RE_ID_AC = re.compile(r"^\s*((?:AC|CA)[\s\-_#]?\d+)\s*[:.)\-]?\s*", re.I)


def _norm_id(s: str) -> str:
    m = re.match(r"(?i)(AC|CA)[\s\-_#]?(\d+)", s.strip())
    return f"AC{int(m.group(2))}" if m else s.strip().upper()


def parsear_ac(html_txt: str | None) -> list[dict]:
    """Los criterios del campo AcceptanceCriteria (HTML de Azure).

    Un criterio por <li>; si no hay lista, uno por linea no vacia. Si el texto trae su
    id (`AC2:`, `CA 3 -`), se usa; si no, se numeran en orden AC1..ACn. Esa numeracion
    es la que los tests tienen que citar en su titulo.
    """
    if not html_txt or not html_txt.strip():
        return []
    t = html_txt
    items = re.findall(r"(?is)<li[^>]*>(.*?)</li>", t)
    if not items:
        t = re.sub(r"(?i)<br\s*/?>|</p>|</div>", "\n", t)
        items = t.split("\n")
    out, n = [], 0
    for raw in items:
        txt = html.unescape(re.sub(r"<[^>]+>", " ", raw))
        txt = re.sub(r"\s+", " ", txt).strip(" -*•")
        if not txt:
            continue
        n += 1
        m = _RE_ID_AC.match(txt)
        if m:
            out.append({"id": _norm_id(m.group(1)), "texto": txt[m.end():].strip() or txt})
        else:
            out.append({"id": f"AC{n}", "texto": txt})
    return out


def _cita(titulo: str) -> set[str]:
    return {_norm_id(m.group(0)) for m in re.finditer(r"(?i)\b(?:AC|CA)[\s\-_#]?\d+\b", titulo or "")}


def cobertura_ac(acs: list[dict], pruebas: list[dict]) -> list[dict]:
    """Cada AC con los tests que lo citan. Cubierto = al menos uno que lo cita y paso."""
    res = []
    for ac in acs:
        citan = [p for p in pruebas if ac["id"] in _cita(p.get("titulo", ""))]
        res.append({
            **ac,
            "pruebas": [{"titulo": p["titulo"], "estado": p["estado"]} for p in citan][:8],
            "cubierto": any(p["estado"] == "paso" for p in citan),
            "falla": any(p["estado"] == "fallo" for p in citan),
        })
    return res


# ------------------------------------------------------------ reporte de e2e


def leer_reporte(datos: dict | None) -> dict | None:
    """Normaliza un reporte JSON de jest o de Playwright.

    Devuelve {formato, total, pasaron, fallaron, saltados, pruebas[{titulo, estado, archivo, ms}]}.
    """
    if not isinstance(datos, dict):
        return None
    pruebas: list[dict] = []
    if "testResults" in datos:  # jest
        fmt = "jest"
        for f in datos.get("testResults") or []:
            arch = Path(f.get("name") or "").name
            for a in f.get("assertionResults") or []:
                st = a.get("status")
                pruebas.append({"titulo": a.get("fullName") or a.get("title") or "",
                                "estado": "paso" if st == "passed" else "fallo" if st == "failed" else "salto",
                                "archivo": arch, "ms": a.get("duration")})
    elif "suites" in datos:  # playwright
        fmt = "playwright"

        def bajar(s: dict, ruta: list[str], arch: str):
            arch = s.get("file") or arch
            for sp in s.get("specs") or []:
                titulo = " > ".join([*ruta, sp.get("title") or ""]).strip(" >")
                for t in sp.get("tests") or [None]:
                    res = ((t or {}).get("results") or [{}])[-1]
                    st = (t or {}).get("status") or ("expected" if sp.get("ok") else "unexpected")
                    estado = "paso" if st in ("expected", "flaky") else "salto" if st == "skipped" else "fallo"
                    proy = (t or {}).get("projectName") or ""
                    adj = [a.get("path") for a in res.get("attachments") or []
                           if a.get("path") and str(a.get("contentType", "")).startswith(("image/", "video/"))]
                    pruebas.append({"titulo": titulo + (f" [{proy}]" if proy else ""), "estado": estado,
                                    "archivo": Path(arch or "").name, "ms": res.get("duration"), "adjuntos": adj[:4]})
            for hija in s.get("suites") or []:
                bajar(hija, [*ruta, hija.get("title") or ""] if hija.get("title") != Path(arch or "").name else ruta, arch)

        for s in datos.get("suites") or []:
            bajar(s, [], s.get("file") or "")
    elif isinstance(datos.get("pasos"), list):  # resumen de la caja (dotnet trx)
        fmt = "pasos"
        for x in datos["pasos"]:
            nombre = x.get("nombre") or ""
            res = (x.get("resultado") or "").lower()
            estado = "paso" if x.get("ok") or res == "passed" else "salto" if res in ("notexecuted", "skipped") else "fallo"
            corto = nombre.split("(")[0].rsplit(".", 2)
            pruebas.append({"titulo": " > ".join(corto[-2:]).replace("_", " ") if len(corto) >= 2 else nombre,
                            "estado": estado, "archivo": corto[0] if len(corto) == 3 else "", "ms": None})
    else:
        return None
    return {
        "formato": fmt,
        "total": len(pruebas),
        "pasaron": sum(p["estado"] == "paso" for p in pruebas),
        "fallaron": sum(p["estado"] == "fallo" for p in pruebas),
        "saltados": sum(p["estado"] == "salto" for p in pruebas),
        "pruebas": pruebas[:400],
    }


# ---------------------------------------------------------------- actividad

CPU_ACTIVA = 15.0       # % de CPU de la caja a partir del cual "esta haciendo algo"
QUIETA_MIN = 10         # sin tocar archivos ni CPU
ESTANCADA_MIN = 45      # quieta tanto tiempo = alguien tiene que mirar


def actividad(c: dict, ahora: _dt.datetime | None = None) -> dict:
    """Una palabra y un tono para lo que hace la caja AHORA.

    tono: activo (algo corre), atencion (frena o requiere persona), quieto, apagado, listo.
    """
    a = c.get("actividad") or {}
    m = c.get("metricas") or {}
    fase = c.get("fase") or ""
    etapa = a.get("etapa") or ""
    viva = m.get("viva")
    cpu = m.get("cpuPct")
    ult = a.get("ultimoCambio") or c.get("actualizado")
    quieta = _minutos(max(filter(None, [a.get("ultimoCambio"), c.get("actualizado")]), default=None), ahora)
    agente = (c.get("sesionAgente") or "").lower()

    if fase == "escalado":
        return {"palabra": "escalada: necesita destrabar", "tono": "atencion", "desde": c.get("actualizado")}
    if fase == "frenado":
        return {"palabra": f"frenada en {c.get('ultimoGate') or 'un gate'}", "tono": "atencion", "desde": c.get("actualizado")}
    if fase == "listo":
        return {"palabra": "publicada", "tono": "listo", "desde": c.get("actualizado")}
    if fase == "cerrado":
        return {"palabra": "cerrada (PR mergeado por fuera del reloj)", "tono": "listo", "desde": c.get("actualizado")}
    if viva is False:
        return {"palabra": "caja apagada", "tono": "apagado", "desde": ult}
    if etapa == "publicando":
        return {"palabra": "publicando (gates de salida)", "tono": "activo", "desde": a.get("desde")}
    if etapa == "gates":
        return {"palabra": f"corriendo {a.get('detalle') or 'gate'}", "tono": "activo", "desde": a.get("desde")}
    if agente in ("waiting", "blocked"):
        return {"palabra": "espera tu respuesta en Orca", "tono": "atencion", "desde": ult}
    if isinstance(cpu, (int, float)) and cpu >= CPU_ACTIVA:
        return {"palabra": f"procesando ({cpu:.0f}% CPU)", "tono": "activo", "desde": a.get("desde") or ult}
    if etapa in ("codigo", "tests", "e2e", "docs") and (quieta is None or quieta < QUIETA_MIN):
        return {"palabra": {"codigo": "editando codigo", "tests": "escribiendo tests", "e2e": "escribiendo e2e",
                            "docs": "escribiendo docs"}[etapa], "tono": "activo", "desde": a.get("desde")}
    if agente == "working":
        return {"palabra": "el agente esta trabajando", "tono": "activo", "desde": ult}
    if agente == "done" and fase == "trabajando":
        return {"palabra": "el agente termino y no publico", "tono": "atencion", "desde": ult}
    if fase == "admitido" or etapa == "sin-cambios":
        if quieta is not None and quieta >= ESTANCADA_MIN:
            return {"palabra": "admitida y sin arrancar", "tono": "atencion", "desde": ult}
        return {"palabra": "por arrancar", "tono": "quieto", "desde": ult}
    if quieta is not None and quieta >= ESTANCADA_MIN:
        return {"palabra": "estancada", "tono": "atencion", "desde": ult}
    return {"palabra": "quieta (pensando o esperando)", "tono": "quieto", "desde": ult}


# --------------------------------------------------------------- veredicto


def chip_gates(c: dict) -> dict:
    cor = c.get("corrida") or {}
    gates = cor.get("gates") or []
    if not gates:
        return {"estado": "falta", "texto": "sin corrida"}
    rojos = [g["nombre"] for g in gates if not g.get("verde")]
    if rojos:
        return {"estado": "mal", "texto": "rojo: " + ", ".join(rojos)}
    if cor.get("tipo") != "publicar":
        return {"estado": "duda", "texto": f"{len(gates)} verdes en un paso (no es la corrida de salida)"}
    pre = [g["nombre"] for g in gates if g.get("exit") not in (0, None)]
    if pre:
        return {"estado": "duda", "texto": f"{len(gates)} verdes; {', '.join(pre)} con fallos preexistentes de la base"}
    return {"estado": "ok", "texto": f"{len(gates)}/{len(gates)} verdes"}


def chip_e2e(ev: dict | None) -> dict:
    if not ev or ev.get("error"):
        return {"estado": "falta", "texto": (ev or {}).get("error") or "sin leer"}
    r = ev.get("e2e")
    if not r:
        return {"estado": "falta", "texto": "sin reporte e2e"}
    if r["fallaron"]:
        return {"estado": "mal", "texto": f"{r['fallaron']} fallan de {r['total']}"}
    if not r["pasaron"]:
        return {"estado": "falta", "texto": "reporte vacio"}
    if ev.get("e2eViejo"):
        return {"estado": "duda", "texto": f"{r['pasaron']} pasan, reporte anterior a la corrida"}
    return {"estado": "ok", "texto": f"{r['pasaron']} pasan"}


def chip_ac(wi: dict | None, cob: list[dict] | None) -> dict:
    if not wi or wi.get("error"):
        return {"estado": "falta", "texto": (wi or {}).get("error") or "tarjeta sin leer"}
    if not wi.get("ac"):
        return {"estado": "duda", "texto": "la tarjeta no tiene AC" if wi.get("tipo") != "Bug" else "bug sin AC"}
    cub = sum(1 for x in cob or [] if x["cubierto"])
    tot = len(wi["ac"])
    if any(x.get("falla") for x in cob or []):
        return {"estado": "mal", "texto": f"{cub}/{tot}, con un test de AC fallando"}
    return {"estado": "ok" if cub == tot else "duda", "texto": f"{cub}/{tot} AC con test"}


def chip_revision(c: dict, pr: dict | None) -> dict:
    v = c.get("veredicto")
    if not v:
        return {"estado": "falta", "texto": "sin revisor"}
    if not v.get("aprobado"):
        return {"estado": "mal", "texto": "revisor rechazo"}
    head = (pr or {}).get("head")
    if not head:
        return {"estado": "duda", "texto": f"aprobado {str(v.get('sha'))[:8]}; no veo el commit del PR"}
    if head != v.get("sha"):
        return {"estado": "duda", "texto": f"aprobado {str(v.get('sha'))[:8]}, el PR va por {head[:8]}"}
    return {"estado": "ok", "texto": f"aprobado sobre {head[:8]}"}


def chip_pr(pr: dict | None, pr_estado: str | None) -> dict:
    if pr:
        if pr.get("borrador"):
            return {"estado": "duda", "texto": f"PR {pr['id']} en borrador"}
        if pr.get("estado") == "cambios":
            return {"estado": "mal", "texto": f"PR {pr['id']}: piden cambios"}
        return {"estado": "ok", "texto": f"PR {pr['id']} " + ("aprobado" if pr.get("estado") == "aprobado" else "abierto")}
    return {"estado": "falta", "texto": "sin PR abierto" if pr_estado != "desconocido" else "PR sin leer"}


def chip_informe(c: dict, ev: dict | None) -> dict | None:
    """Solo si el harness prende reglas.informe. Sin el HTML de esta corrida no se aprueba."""
    if not (c.get("reglas") or {}).get("informe"):
        return None
    if not ev or ev.get("error"):
        return {"estado": "falta", "texto": "informe sin leer"}
    if not ev.get("informeHtml"):
        return {"estado": "falta", "texto": "sin .caja/informe.html"}
    if ev.get("informeViejo"):
        return {"estado": "mal", "texto": "informe.html anterior a la corrida"}
    return {"estado": "ok", "texto": "informe.html de esta corrida"}


def veredicto(c: dict, wi: dict | None, ev: dict | None, cob: list[dict] | None) -> dict:
    chips = {
        "gates": chip_gates(c),
        "e2e": chip_e2e(ev),
        "ac": chip_ac(wi, cob),
        "revision": chip_revision(c, c.get("pr")),
        "pr": chip_pr(c.get("pr"), c.get("prEstado")),
    }
    inf = chip_informe(c, ev)
    if inf is not None:
        chips["informe"] = inf
    estados = [x["estado"] for x in chips.values()]
    if "mal" in estados:
        v = "frena"
    elif "falta" in estados:
        v = "incompleta"
    elif "duda" in estados:
        v = "mirar"
    else:
        v = "shipear"
    motivos = [f"{k}: {x['texto']}" for k, x in chips.items() if x["estado"] != "ok"]
    return {"veredicto": v, "chips": chips, "motivos": motivos}


# --------------------------------------------------------------- despliegue

def ambiente_wi(conf: dict, tipo: str) -> dict | None:
    """Donde guarda el tracker el ambiente al que llego un WI: campo, valores en orden y cual
    corresponde a qa y a prod. Sale de `ambienteWI` en despliegue.json (por tipo de WI, `*` como
    comodin) porque cada proceso de Azure lo modela con un campo propio. Sin configurar: None, y
    la tarjeta no se compara ni se mueve."""
    amb = conf.get("ambienteWI") or {}
    c = amb.get(tipo) or amb.get("*")
    if not isinstance(c, dict) or not c.get("campo") or not c.get("orden"):
        return None
    return c


def rango_env(c: dict, valor: str | None) -> int:
    """Posicion del valor en `orden`, sin distinguir mayusculas; un valor desconocido cuenta como vacio."""
    v = (valor or "").strip().lower()
    return next((i for i, x in enumerate(c["orden"]) if str(x).lower() == v), 0)


BUILD_MIN = 4  # minutos que tarda un build tipico: un bump antes de 2x esto puede no contener el merge

_RE_BUMP = re.compile(r"(?i)update\s+(\S+)\s+image\s+to\s+(\S+)")


def parsear_bump(comentario: str) -> dict | None:
    m = _RE_BUMP.search(comentario or "")
    if not m:
        return None
    ref = m.group(2)
    tag = ref.rsplit(":", 1)[-1] if ":" in ref.rsplit("/", 1)[-1] else ""
    nombre = ref.rsplit(":", 1)[0] if tag else ref
    num = re.match(r"(\d+)", tag)
    return {"imagen": nombre.split("/", 1)[-1] if "/" in nombre else nombre, "ref": ref, "tag": tag,
            "build": int(num.group(1)) if num else None}


def _sufijo_imagen(ref: str, imagen: str) -> bool:
    """Se compara el ultimo tramo del nombre: qa y prod suelen usar registros distintos
    (`registry/x/api:224-qa`, `registry/y/api:19-prod`) para el mismo servicio."""
    base = ref.rsplit(":", 1)[0] if ":" in ref.rsplit("/", 1)[-1] else ref
    return base.rsplit("/", 1)[-1] == imagen.rsplit("/", 1)[-1]


def build_corriendo(imagenes: list[str], imagen: str) -> list[int]:
    out = []
    for ref in imagenes or []:
        if _sufijo_imagen(ref, imagen):
            m = re.match(r"(\d+)", ref.rsplit(":", 1)[-1])
            if m:
                out.append(int(m.group(1)))
    return sorted(out)


def seguir_ambiente(merge_ts: str | None, imagen: str, bumps: list[dict], argo: dict | None,
                    ahora: _dt.datetime | None = None) -> dict:
    """Un cambio mergeado (a la rama de ese ambiente) contra el repo de infra y Argo.

    La imagen que contiene el merge se infiere por orden temporal: el primer commit de
    infra que sube esa imagen despues del merge. El panel lo rotula como inferido.
    """
    ahora = ahora or _ahora()
    if not merge_ts:
        return {"paso": "sin-merge", "texto": "todavia no mergeado", "tono": "quieto"}
    t_merge = _ts(merge_ts)
    propios = sorted([b for b in bumps if b.get("imagen") and _sufijo_imagen(b["ref"], imagen)
                      and _ts(b["fecha"]) and _ts(b["fecha"]) >= t_merge], key=lambda b: b["fecha"])
    espera = (ahora - t_merge).total_seconds() / 60.0
    if not propios:
        alerta = espera >= 20
        return {"paso": "construyendo", "tono": "atencion" if alerta else "activo",
                "texto": (f"mergeado hace {espera:.0f} min y sin imagen nueva: mirar el CI y el registro de imagenes"
                          if alerta else f"construyendo imagen (mergeado hace {espera:.0f} min)")}
    b = propios[0]
    if not argo or argo.get("error"):
        return {"paso": "imagen", "build": b["build"], "tono": "atencion",
                "texto": f"imagen {b['tag']} (inferida); Argo sin leer: {(argo or {}).get('error', '')}".strip()}
    corriendo = build_corriendo(argo.get("imagenes") or [], imagen)
    # La salud que importa es la del Deployment de ese servicio, no la de toda la app.
    rec = (argo.get("recursos") or {}).get(imagen.rsplit("/", 1)[-1])
    if rec:
        sano = rec.get("health") == "Healthy" and rec.get("sync") == "Synced"
        estado_txt = f"{rec.get('sync')}/{rec.get('health')}" + (f": {rec['mensaje']}" if rec.get("mensaje") else "")
    else:
        sano = argo.get("health") == "Healthy" and argo.get("sync") == "Synced"
        estado_txt = f"app {argo.get('sync')}/{argo.get('health')}"
    if not corriendo or max(corriendo) < (b["build"] or 0):
        demora = (ahora - _ts(b["fecha"])).total_seconds() / 60.0
        return {"paso": "imagen", "build": b["build"], "tono": "atencion" if demora >= 15 else "activo",
                "texto": f"imagen {b['tag']} lista hace {demora:.0f} min; Argo todavia corre "
                         f"{', '.join(map(str, corriendo)) or 'otra'}"}
    if len(corriendo) > 1 or not sano:
        conviven = f"; {imagen} {' y '.join(map(str, corriendo))} a la vez" if len(corriendo) > 1 else ""
        return {"paso": "desplegando", "build": b["build"], "tono": "atencion",
                "texto": f"{imagen} en Argo {estado_txt}{conviven}"}
    # El build no lleva el SHA: el primer bump posterior al merge pudo haber arrancado antes.
    # Es seguro si corre un build posterior a ese, o si el bump llego bastante despues del merge.
    seguro = max(corriendo) > (b["build"] or 0) or \
        (_ts(b["fecha"]) - t_merge).total_seconds() / 60.0 >= 2 * BUILD_MIN
    return {"paso": "sano", "build": b["build"], "tono": "listo", "seguro": seguro,
            "texto": f"{imagen}:{corriendo[-1]} corriendo, Synced/Healthy"
                     + ("" if seguro else " (inferido: puede ser el build anterior al merge; espero el siguiente)")}


def imagen_de_caja(c: dict, conf_repo: dict) -> str | None:
    servicios = conf_repo.get("servicios") or []
    titulo = (c.get("titulo") or "")
    pref = c.get("prTitlePrefix") or ""
    for s in servicios:
        p = s.get("prefijo")
        if p and (pref.strip() == p.strip() or titulo.startswith(p.strip())):
            return s["imagen"]
    sin_pref = [s for s in servicios if not s.get("prefijo")]
    if sin_pref:
        return sin_pref[0]["imagen"]
    return servicios[0]["imagen"] if len(servicios) == 1 else None


def despliegue(c: dict, wi: dict | None, merges: dict, conf: dict, bumps: dict, argo: dict,
               ahora: _dt.datetime | None = None) -> dict | None:
    """Estado de despliegue de una caja listo: por ambiente, mas lo que dice la tarjeta."""
    repo = ((c.get("tracker") or {}).get("repo")) or ""
    cr = (conf.get("repos") or {}).get(repo)
    rama = c.get("rama") or ""
    m = merges.get((repo, rama))
    if c.get("pr"):
        base = {"etapa": "por-aprobar", "texto": "PR abierto esperando aprobacion", "tono": "quieto"}
    elif m and m.get("estado") == "abandonado":
        base = {"etapa": "abandonada", "texto": f"PR {m.get('id')} abandonado", "tono": "apagado"}
    elif not m:
        base = {"etapa": "sin-pr", "texto": "no veo PR abierto ni mergeado de esta rama", "tono": "atencion"}
    else:
        base = None
    out = {"ambientes": {}, "tarjeta": None, "propuesta": None, "configurado": bool(cr)}
    if wi and not wi.get("error"):
        out["tarjeta"] = {"campo": wi.get("campoEnv"), "valor": wi.get("env") or "", "estado": wi.get("estado")}
        if not ambiente_wi(conf, wi.get("tipo") or ""):
            out["tarjeta"]["sinConfigurar"] = True
    if base:
        out.update(base)
        return out
    if not cr:
        out.update({"etapa": "mergeada", "tono": "quieto",
                    "texto": f"mergeado (PR {m['id']}); repo {repo} sin mapeo de Argo en despliegue.json"})
        return out
    imagen = imagen_de_caja(c, cr)
    if not imagen:
        out.update({"etapa": "mergeada", "tono": "atencion",
                    "texto": "mergeado; no se a que imagen va (agregar 'prefijo' en despliegue.json)"})
        return out
    etapa, texto, tono = "mergeada", "", "activo"
    for amb in ("qa", "prod"):
        ca = cr.get(amb)
        if not ca:
            continue
        mts = m.get("mergeado") if amb == "qa" else (m.get("enProd") or {}).get("fecha")
        s = seguir_ambiente(mts, imagen, bumps.get((repo, amb)) or [], argo.get(ca.get("argo")), ahora)
        s["app"] = ca.get("argo")
        out["ambientes"][amb] = s
        if s["paso"] == "sin-merge":
            continue
        etapa = f"{amb}:{s['paso']}"
        texto, tono = f"{amb.upper()}: {s['texto']}", s["tono"]
    out.update({"etapa": etapa, "texto": texto or f"mergeado (PR {m['id']})", "tono": tono, "imagen": imagen})
    # La tarjeta: adelantada (dice un ambiente al que no llego) o atrasada (llego y no lo dice).
    if wi and not wi.get("error"):
        ca_wi = ambiente_wi(conf, wi.get("tipo") or "")
        if ca_wi:
            comparar_tarjeta(out, wi, ca_wi)
        if out["ambientes"].get("prod", {}).get("paso") == "sano":
            out["etapa"] = "en-prod"
    return out


def comparar_tarjeta(out: dict, wi: dict, ca_wi: dict) -> None:
    """Propone adelantar el ambiente de la tarjeta si el cambio llego sano (con certeza) a uno
    posterior, o avisa si la tarjeta dice un ambiente al que el cambio no llego sano."""
    r_tarjeta = rango_env(ca_wi, wi.get("env"))
    rango_amb = {a: rango_env(ca_wi, ca_wi[a]) for a in ("qa", "prod") if ca_wi.get(a)}
    sanos = [a for a, s in out["ambientes"].items() if s["paso"] == "sano" and a in rango_amb]
    seguros = [a for a in sanos if out["ambientes"][a].get("seguro")]
    llego = max([rango_amb[a] for a in sanos], default=0)
    amb_seguro = max(seguros, key=lambda a: rango_amb[a], default=None)
    if amb_seguro and r_tarjeta < rango_amb[amb_seguro]:
        out["propuesta"] = {"campo": ca_wi["campo"], "de": wi.get("env") or "", "a": ca_wi[amb_seguro]}
        out["tarjeta"]["aviso"] = f"la tarjeta dice '{wi.get('env') or 'vacio'}' y ya esta sano en {amb_seguro.upper()}"
    elif r_tarjeta > llego and r_tarjeta >= rango_amb.get("qa", 0) > 0:
        out["tarjeta"]["aviso"] = f"la tarjeta dice '{wi.get('env')}' y no lo veo sano en ese ambiente"


# ---------------------------------------------------- lectores (con red, cache)


class Cache:
    def __init__(self):
        self.d: dict = {}
        self.traba = threading.Lock()

    def get(self, k, ttl: float):
        with self.traba:
            v = self.d.get(k)
        if v and time.monotonic() - v[0] < ttl:
            return v[1]
        return None

    def put(self, k, val):
        with self.traba:
            self.d[k] = (time.monotonic(), val)
        return val

    def ultimo(self, k):
        with self.traba:
            v = self.d.get(k)
        return v[1] if v else None


def proyectar_wi(d: dict, conf: dict | None = None) -> dict:
    f = d.get("fields") or {}
    tipo = f.get("System.WorkItemType") or ""
    campo = (ambiente_wi(conf or {}, tipo) or {}).get("campo")
    return {"id": str(d.get("id")), "tipo": tipo, "estado": f.get("System.State") or "",
            "titulo": f.get("System.Title") or "", "campoEnv": campo, "env": f.get(campo) or "",
            "ac": parsear_ac(f.get("Microsoft.VSTS.Common.AcceptanceCriteria"))}


def leer_wi(org: str, wid: str, conf: dict | None = None) -> dict:
    if not re.fullmatch(r"\d+", str(wid)):
        return {"id": wid, "error": "id no numerico"}
    rc, out, err = _run(["az", "boards", "work-item", "show", "--org", org, "--id", str(wid), "-o", "json"])
    if rc != 0:
        return {"id": wid, "error": _motivo(err or out)}
    try:
        return proyectar_wi(json.loads(out), conf)
    except ValueError:
        return {"id": wid, "error": "respuesta ilegible"}


def proyectar_merges(salida: str) -> dict:
    """`az repos pr list --status all` -> {rama_origen: {id, estado, mergeado, destino}} (el mas nuevo gana)."""
    res: dict = {}
    for p in json.loads(salida or "[]"):
        rama = (p.get("sourceRefName") or "").replace("refs/heads/", "")
        dst = (p.get("targetRefName") or "").replace("refs/heads/", "")
        st = p.get("status")
        fila = {"id": p.get("pullRequestId"), "destino": dst, "estado": "mergeado" if st == "completed" else
                "abandonado" if st == "abandoned" else "abierto", "mergeado": p.get("closedDate") if st == "completed" else None}
        prev = res.get(rama)
        if not prev or (fila["id"] or 0) > (prev["id"] or 0):
            res[rama] = fila
    return res


def leer_merges(org: str, project: str, repo: str, rama_qa: str = "qa", rama_prod: str = "main") -> dict:
    rc, out, err = _run(["az", "repos", "pr", "list", "--org", org, "--project", project, "--repository", repo,
                         "--status", "all", "--top", "300", "-o", "json"], timeout=60)
    if rc != 0:
        return {"error": _motivo(err or out)}
    try:
        crudo = json.loads(out or "[]")
    except ValueError:
        return {"error": "respuesta ilegible"}
    porrama = proyectar_merges(json.dumps([p for p in crudo if (p.get("targetRefName") or "").endswith("/" + rama_qa)]))
    # Release qa -> main: un cambio esta en prod (rama) cuando un PR qa->main se completo despues de su merge.
    releases = sorted([p.get("closedDate") for p in crudo if p.get("status") == "completed"
                       and (p.get("targetRefName") or "").endswith("/" + rama_prod)
                       and (p.get("sourceRefName") or "").endswith("/" + rama_qa) and p.get("closedDate")])
    for f in porrama.values():
        if f.get("mergeado"):
            sig = next((r for r in releases if r > f["mergeado"]), None)
            f["enProd"] = {"fecha": sig} if sig else None
    return {"ramas": porrama}


def leer_bumps(org: str, project: str, repo: str, path: str) -> list[dict] | dict:
    rc, out, err = _run(["az", "devops", "invoke", "--org", org, "--area", "git", "--resource", "commits",
                         "--route-parameters", f"project={project}", f"repositoryId={repo}",
                         "--query-parameters", "$top=200", f"searchCriteria.itemPath={path}",
                         "--api-version", "7.1", "-o", "json"], timeout=60)
    if rc != 0:
        return {"error": _motivo(err or out)}
    res = []
    for cm in (json.loads(out or "{}").get("value") or []):
        b = parsear_bump(cm.get("comment") or "")
        if b:
            b.update(fecha=(cm.get("committer") or {}).get("date"), commit=cm.get("commitId"))
            res.append(b)
    return res


def leer_argo(app: str) -> dict:
    rc, out, err = _run(["argocd", "app", "get", app, "--grpc-web", "-o", "json"], timeout=40)
    if rc != 0 or not out.strip():
        return {"error": _motivo(err) if err else "argocd vacio (red o sesion)"}
    try:
        d = json.loads(out)
    except ValueError:
        return {"error": "respuesta ilegible"}
    s = d.get("status") or {}
    hist = s.get("history") or []
    return {"sync": (s.get("sync") or {}).get("status"), "health": (s.get("health") or {}).get("status"),
            "imagenes": (s.get("summary") or {}).get("images") or [],
            "ultimoDeploy": hist[-1].get("deployedAt") if hist else None,
            "recursos": {r.get("name"): {"health": (r.get("health") or {}).get("status"),
                                         "mensaje": (r.get("health") or {}).get("message") or "",
                                         "sync": r.get("status")}
                         for r in s.get("resources") or []
                         if r.get("kind") in ("Deployment", "StatefulSet", "Rollout", "DaemonSet")},
            "operacion": (s.get("operationState") or {}).get("phase")}


def leer_evidencia(c: dict, ssh: str | None) -> dict:
    """Lee .caja/e2e.json (y test.json) del worktree de la caja: local o por ssh, solo lectura."""
    wt = c.get("worktree") or ""
    rel = c.get("e2e") or ".caja/e2e.json"
    if not wt or ".." in rel.split("/") or rel.startswith("/"):
        return {"error": "sin worktree"}
    archivos = {"e2e": f"{wt.rstrip('/')}/{rel}", "test": f"{wt.rstrip('/')}/.caja/test.json"}
    script = "; ".join(f"echo '@@{k}'; stat -c %Y {shlex.quote(p)} 2>/dev/null || stat -f %m {shlex.quote(p)} 2>/dev/null; "
                       f"cat {shlex.quote(p)} 2>/dev/null" for k, p in archivos.items())
    gal = shlex.quote(f"{wt.rstrip('/')}/{DIR_GALERIA}")
    inf = shlex.quote(f"{wt.rstrip('/')}/.caja/informe.html")
    script += (f"; echo '@@informe'; stat -c %Y {inf} 2>/dev/null || stat -f %m {inf} 2>/dev/null; echo")
    script += (f"; echo '@@galeria'; echo; cd {gal} 2>/dev/null && for f in * */* */*/*; do [ -f \"$f\" ] && "
               f"echo \"$(stat -c '%s %Y' \"$f\" 2>/dev/null || stat -f '%z %m' \"$f\") $f\"; done; true")
    if ssh:
        cmd = ["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", ssh, "sudo", "sh", "-c", shlex.quote(script)]
    else:
        cmd = ["sh", "-c", script]
    rc, out, err = _run(cmd, timeout=40)
    if rc == 255:
        return {"error": "sin respuesta por ssh"}
    partes = {}
    for bloque in out.split("@@")[1:]:
        k, _, resto = bloque.partition("\n")
        mt, _, cuerpo = resto.partition("\n")
        partes[k.strip()] = (mt.strip(), cuerpo)
    ev: dict = {"leido": _ahora().isoformat(timespec="seconds")}
    ev["galeria"] = parsear_galeria(partes.get("galeria", ("", ""))[1])
    mt_inf, _ = partes.get("informe", ("", ""))
    ev["informeHtml"] = bool(mt_inf.strip().split()[:1] and mt_inf.strip().split()[0].isdigit())
    if ev["informeHtml"]:
        ev["informeMtime"] = _dt.datetime.fromtimestamp(int(mt_inf.strip().split()[0])).astimezone().isoformat(timespec="seconds")
    for k in ("e2e", "test"):
        mt, cuerpo = partes.get(k, ("", ""))
        try:
            ev[k] = leer_reporte(json.loads(cuerpo)) if cuerpo.strip() else None
        except ValueError:
            ev[k] = None
        if mt.isdigit():
            ev[k + "Mtime"] = _dt.datetime.fromtimestamp(int(mt)).astimezone().isoformat(timespec="seconds")
    ini = _ts((c.get("corrida") or {}).get("inicio"))
    m_e2e = _ts(ev.get("e2eMtime"))
    ev["e2eViejo"] = bool(ini and m_e2e and (c.get("corrida") or {}).get("tipo") == "publicar"
                          and m_e2e < ini - _dt.timedelta(seconds=2))
    m_inf = _ts(ev.get("informeMtime"))
    ev["informeViejo"] = bool(ini and m_inf and (c.get("corrida") or {}).get("tipo") == "publicar"
                              and m_inf < ini - _dt.timedelta(seconds=2))
    return ev


# ------------------------------------------------------- galeria de evidencias

DIR_GALERIA = ".caja/evidencia"
TIPOS = {"png": "imagen", "jpg": "imagen", "jpeg": "imagen", "gif": "imagen", "webp": "imagen",
         "webm": "video", "mp4": "video", "zip": "traza", "txt": "texto", "log": "texto",
         "json": "texto", "md": "texto", "html": "html"}
MIME = {"png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg", "gif": "image/gif", "webp": "image/webp",
        "webm": "video/webm", "mp4": "video/mp4", "zip": "application/zip", "txt": "text/plain; charset=utf-8",
        "log": "text/plain; charset=utf-8", "json": "application/json; charset=utf-8",
        "md": "text/plain; charset=utf-8", "html": "text/plain; charset=utf-8"}


def nombre_galeria_valido(nombre: str) -> bool:
    """Ruta relativa dentro de .caja/evidencia, sin saltos de directorio ni rarezas de shell."""
    return bool(re.fullmatch(r"[\w.\- ]+(/[\w.\- ]+){0,2}", nombre or "")) and ".." not in nombre.split("/")


def parsear_galeria(salida: str) -> list[dict]:
    """Lineas `<bytes> <mtime> <ruta>` -> items. El AC se lee del nombre (`AC2-...png`)."""
    out = []
    for linea in (salida or "").splitlines():
        partes = linea.strip().split(" ", 2)
        if len(partes) != 3 or not partes[0].isdigit() or not partes[1].isdigit():
            continue
        nombre = partes[2]
        ext = nombre.rsplit(".", 1)[-1].lower() if "." in nombre else ""
        if ext not in TIPOS or not nombre_galeria_valido(nombre) or Path(nombre).name.startswith("."):
            continue
        out.append({"nombre": nombre, "tipo": TIPOS[ext], "bytes": int(partes[0]),
                    "fecha": _dt.datetime.fromtimestamp(int(partes[1])).astimezone().isoformat(timespec="seconds"),
                    "ac": sorted(_cita(nombre.replace("_", " ").replace("-", " ")))})
    out.sort(key=lambda x: x["fecha"], reverse=True)
    return out[:200]


def leer_archivo_galeria(c: dict, nombre: str, ssh: str | None, tope: int = 25 * 1024 * 1024) -> tuple[bytes, str] | None:
    if not nombre_galeria_valido(nombre):
        return None
    wt = (c.get("worktree") or "").rstrip("/")
    if not wt:
        return None
    ruta = f"{wt}/{DIR_GALERIA}/{nombre}"
    ext = nombre.rsplit(".", 1)[-1].lower()
    if ext not in MIME:
        return None
    cmd = (["ssh", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8", ssh, "sudo", "head", "-c", str(tope), shlex.quote(ruta)]
           if ssh else ["head", "-c", str(tope), ruta])
    try:
        r = subprocess.run(cmd, capture_output=True, timeout=60)
    except (subprocess.TimeoutExpired, FileNotFoundError):
        return None
    if r.returncode != 0:
        return None
    return r.stdout, MIME[ext]


# ------------------------------------------------------- seguimiento de fondo


def leer_conf(path: Path | None = None) -> dict:
    p = path or Path.home() / ".config" / "agent-box" / "despliegue.json"
    try:
        return json.loads(p.read_text())
    except (OSError, ValueError):
        return {}


def es_medicion(c: dict) -> bool:
    """Cajas que miden la base (no son un WI): fuera del flujo."""
    t = (c.get("titulo") or "").lower()
    return t.startswith("base ") or "no es un work item" in t


class Seguimiento:
    """Lee en un hilo aparte todo lo que pide red: tarjetas, evidencia, merges, infra y Argo.

    El panel nunca espera: arma con lo ultimo que hay y marca 'sin leer' lo que falta.
    """

    TTL_WI, TTL_MERGES, TTL_BUMPS, TTL_ARGO = 300, 90, 90, 30

    def __init__(self, conf: dict | None = None, ssh_de_nodo=None, lectores: dict | None = None,
                 archivo_merges: Path | None = None):
        self.conf = conf if conf is not None else leer_conf()
        self.ssh_de_nodo = ssh_de_nodo or (lambda nodo: None)
        self.cache = Cache()
        self.traba = threading.Lock()
        self.cajas: list[dict] = []
        L = lectores or {}
        self.l_wi = L.get("wi", leer_wi)
        self.l_merges = L.get("merges", leer_merges)
        self.l_bumps = L.get("bumps", leer_bumps)
        self.l_argo = L.get("argo", leer_argo)
        self.l_ev = L.get("evidencia", leer_evidencia)
        self.archivo_merges = archivo_merges
        self.merges_vistos: dict = {}
        if archivo_merges:
            try:
                self.merges_vistos = {tuple(k.split("\t", 1)): v for k, v in json.loads(archivo_merges.read_text()).items()}
            except (OSError, ValueError):
                pass
        self.hilo = threading.Thread(target=self._girar, daemon=True)

    def recordar_merges(self, repo: str, ramas: dict) -> None:
        """Un PR mergeado sale de la ventana de `az repos pr list` a las pocas horas con mucho
        volumen. Lo visto se guarda: una caja mergeada no vuelve a 'sin PR'."""
        cambio = False
        for rama, f in ramas.items():
            k = (repo, rama)
            if self.merges_vistos.get(k) != f:
                self.merges_vistos[k], cambio = f, True
        if cambio and self.archivo_merges:
            try:
                self.archivo_merges.parent.mkdir(parents=True, exist_ok=True)
                self.archivo_merges.write_text(json.dumps({"\t".join(k): v for k, v in self.merges_vistos.items()}))
            except OSError:
                pass

    def arrancar(self):
        self.hilo.start()
        return self

    def pedir(self, cajas: list[dict]) -> None:
        with self.traba:
            self.cajas = [dict(c) for c in cajas]

    def _girar(self):
        while True:
            try:
                self.refrescar()
            except Exception:  # el panel no se cae por esto
                pass
            time.sleep(3)

    def refrescar(self) -> None:
        from concurrent.futures import ThreadPoolExecutor
        with self.traba:
            cajas = list(self.cajas)
        tareas = []
        for c in cajas:
            org = (c.get("tracker") or {}).get("orgUrl") or ""
            if org and self.cache.get(("wi", c["id"]), self.TTL_WI) is None:
                tareas.append((("wi", c["id"]), lambda o=org, i=c["id"]: self.l_wi(o, i, self.conf)))
            if c.get("fase") in ("listo", "frenado", "trabajando") and c.get("worktree"):
                k = ("ev", c.get("nodo"), c["id"])
                if self.cache.get(k, 3600 if c.get("fase") == "listo" else 60) is None:
                    tareas.append((k, lambda cc=c: self.l_ev(cc, self.ssh_de_nodo(cc.get("nodo")))))
        repos = {}
        for c in cajas:
            t = c.get("tracker") or {}
            if t.get("provider") == "azure" and t.get("repo"):
                repos[t["repo"]] = t
        for repo, t in repos.items():
            if self.cache.get(("merges", repo), self.TTL_MERGES) is None:
                tareas.append((("merges", repo), lambda t=t: self.l_merges(t["orgUrl"], t["project"], t["repo"])))
        for repo, cr in (self.conf.get("repos") or {}).items():
            if repo not in repos:
                continue
            for amb in ("qa", "prod"):
                ca = cr.get(amb) or {}
                inf = ca.get("infra") or {}
                if inf and self.cache.get(("bumps", repo, amb), self.TTL_BUMPS) is None:
                    tareas.append((("bumps", repo, amb), lambda i=inf: self.l_bumps(i["org"], i["project"], i["repo"], i["path"])))
                app = ca.get("argo")
                if app and self.cache.get(("argo", app), self.TTL_ARGO) is None:
                    tareas.append((("argo", app), lambda a=app: self.l_argo(a)))
        if not tareas:
            return
        with ThreadPoolExecutor(max_workers=6) as ex:
            futs = [(k, ex.submit(f)) for k, f in tareas]
            for k, fu in futs:
                try:
                    self.cache.put(k, fu.result())
                except Exception as e:  # un lector roto no tapa a los demas
                    self.cache.put(k, {"error": str(e)[:120]})

    # --- armado (sin red)

    def enriquecer(self, cajas: list[dict], ahora: _dt.datetime | None = None) -> dict:
        avisos: list[str] = []
        for c in cajas:
            repo = (c.get("tracker") or {}).get("repo") or ""
            mr = self.cache.ultimo(("merges", repo))
            if isinstance(mr, dict) and mr.get("ramas"):
                self.recordar_merges(repo, mr["ramas"])
        merges = dict(self.merges_vistos)
        bumps, argo = {}, {}
        for repo, cr in (self.conf.get("repos") or {}).items():
            for amb in ("qa", "prod"):
                b = self.cache.ultimo(("bumps", repo, amb))
                if isinstance(b, list):
                    bumps[(repo, amb)] = b
                ca = cr.get(amb) or {}
                if ca.get("argo"):
                    argo[ca["argo"]] = self.cache.ultimo(("argo", ca["argo"]))
        for c in cajas:
            c["medicion"] = es_medicion(c)
            wi = self.cache.ultimo(("wi", c["id"]))
            ev = self.cache.ultimo(("ev", c.get("nodo"), c["id"]))
            c["tarjeta"] = wi
            c["act"] = actividad(c, ahora)
            pruebas = ((ev or {}).get("e2e") or {}).get("pruebas") or []
            cob = cobertura_ac((wi or {}).get("ac") or [], pruebas) if wi and not wi.get("error") else None
            c["cobertura"] = cob
            c["evidencia"] = {k: v for k, v in (ev or {}).items() if k not in ("e2e", "test", "galeria")} if ev else None
            if ev:
                g = ev.get("galeria") or []
                c["evidencia"]["galeria"] = {"total": len(g), "imagenes": sum(x["tipo"] == "imagen" for x in g),
                                             "videos": sum(x["tipo"] == "video" for x in g),
                                             "portada": next((x["nombre"] for x in g if x["tipo"] == "imagen"), None)}
            if ev:
                for k in ("e2e", "test"):
                    r = ev.get(k)
                    c["evidencia"][k] = ({kk: vv for kk, vv in r.items() if kk != "pruebas"} if r else None)
            if c.get("fase") == "listo":
                c["shipeo"] = veredicto(c, wi, ev, cob)
                c["deploy"] = despliegue(c, wi, merges, self.conf, bumps, argo, ahora)
            elif c.get("fase") == "cerrado":
                # Sin corrida de salida no hay veredicto de shipeo; el deploy se sigue igual.
                c["shipeo"] = None
                c["deploy"] = despliegue(c, wi, merges, self.conf, bumps, argo, ahora)
            else:
                c["shipeo"] = None
                c["deploy"] = None
        apps = [{"app": a, **(v or {"error": "sin leer"})} for a, v in argo.items()]
        return {"argo": apps, "avisos": avisos, "configurado": bool(self.conf.get("repos"))}

    def detalle(self, nodo: str, wid: str, cajas: list[dict]) -> dict | None:
        c = next((x for x in cajas if str(x.get("id")) == str(wid) and x.get("nodo") == nodo), None)
        if not c:
            return None
        # Al abrir el detalle se relee: la galeria de una caja trabajando cambia seguido.
        ev = self.cache.put(("ev", nodo, c["id"]), self.l_ev(c, self.ssh_de_nodo(nodo)))
        wi = self.cache.ultimo(("wi", c["id"]))
        pruebas = ((ev or {}).get("e2e") or {}).get("pruebas") or []
        return {"caja": c, "tarjeta": wi, "e2e": (ev or {}).get("e2e"), "galeria": (ev or {}).get("galeria") or [], "test": {k: v for k, v in ((ev or {}).get("test") or {}).items() if k != "pruebas"},
                "cobertura": cobertura_ac((wi or {}).get("ac") or [], pruebas) if wi and not wi.get("error") else None}

    def archivo_galeria(self, nodo: str, wid: str, nombre: str, cajas: list[dict]):
        c = next((x for x in cajas if str(x.get("id")) == str(wid) and x.get("nodo") == nodo), None)
        if not c:
            return None
        k = ("gal", nodo, wid, nombre)
        hit = self.cache.get(k, 120)
        if hit is None:
            hit = self.cache.put(k, leer_archivo_galeria(c, nombre, self.ssh_de_nodo(nodo)) or False)
        return hit or None


def mover_env_tarjeta(org: str, wid: str, campo: str, valor: str, aplicar: bool = False) -> dict:
    """Mueve el Ambiente de la tarjeta. Sin aplicar=True solo dice que haria."""
    cmd = ["az", "boards", "work-item", "update", "--org", org, "--id", str(wid), "--fields", f"{campo}={valor}", "-o", "json"]
    if not aplicar:
        return {"aplicado": False, "comando": " ".join(shlex.quote(x) for x in cmd)}
    rc, out, err = _run(cmd)
    return {"aplicado": rc == 0, "error": _motivo(err) if rc else ""}
