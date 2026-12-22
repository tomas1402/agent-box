"""Adelgazar worktrees: borra dependencias y compilados que se regeneran, nunca trabajo.

Un worktree quieto pesa ~1 GB y casi todo es node_modules o bin/. Borrarlo entero exige que no
tenga nada sin publicar, y eso casi nunca pasa; borrar solo lo regenerable no pierde nada.

Un directorio se borra si se cumplen las tres:
  1. su nombre esta en la lista cerrada de abajo (que git lo ignore no alcanza: tambien ignora
     los .env y la evidencia de .caja/);
  2. git lo ignora y no tiene ni un archivo versionado adentro;
  3. es un worktree o el clon propio de una caja (no un clon principal), esta quieto hace `dias` y
     nadie lo usa (proceso adentro, contenedor que lo monta, u otro que apunta ahi con un symlink).

Sirve igual en un nodo (boxctl gc) y en la maquina de una persona (boxctl adelgazar --raiz DIR).
"""
from __future__ import annotations

import os
import stat
import subprocess
import sys
import time
from concurrent.futures import ThreadPoolExecutor

REGENERABLES = {"node_modules", ".next", ".angular", ".turbo", ".vite", ".jest-cache", "coverage",
                "dist", "build", "TestResults"}
DE_DOTNET = {"bin", "obj"}  # solo al lado de un .csproj/.fsproj: un bin/ suelto puede ser cualquier cosa
EN_CAJA = {"gomod", "gocache", "nuget"}  # caches de paquetes que las cajas dejan en .caja/
EXIGEN_SETUP = {"node_modules"}  # sin esto un gate da rojo hasta volver a preparar
MARCA = "adelgazado"  # .caja/adelgazado: boxd pide `preparar` antes del proximo gate
PROFUNDIDAD = 5


def _correr(cmd: list[str], inp: str | None = None, timeout: int = 300) -> subprocess.CompletedProcess:
    try:
        return subprocess.run(cmd, capture_output=True, text=True, input=inp, timeout=timeout)
    except (OSError, subprocess.TimeoutExpired) as e:
        return subprocess.CompletedProcess(cmd, 1, "", str(e))


def _mtime(p: str) -> float:
    try:
        return os.lstat(p).st_mtime
    except OSError:
        return 0


def explorar(raiz: str, de_cajas: str = "") -> tuple[dict[str, list[str]], set[str]]:
    """Devuelve {worktree: [candidatos]} y los destinos de los symlinks de dependencias.
    `de_cajas` es el directorio de los clones de las cajas: sus hijos directos son de una sola tarea."""
    raiz = os.path.realpath(raiz)
    wts: dict[str, list[str]] = {}
    apuntados: set[str] = set()
    base = raiz.rstrip("/").count("/")

    def bajar(d: str, dueno: str) -> None:
        try:
            entradas = list(os.scandir(d))
        except OSError:
            return
        nombres = {e.name for e in entradas}
        if ".git" in nombres:
            # El clon principal es de donde salen los demas y se deja como esta.
            propio = bool(de_cajas) and os.path.dirname(d) == os.path.realpath(de_cajas)
            dueno = d if propio or os.path.isfile(os.path.join(d, ".git")) else ""
            if dueno:
                wts.setdefault(d, [])
        dotnet = any(n.endswith((".csproj", ".fsproj")) for n in nombres)
        en_caja = os.path.basename(d) == ".caja"
        for e in entradas:
            if e.name == ".git":
                continue
            regenerable = (e.name in REGENERABLES or (dotnet and e.name in DE_DOTNET)
                           or (en_caja and e.name in EN_CAJA))
            if e.is_symlink():
                if regenerable:
                    apuntados.add(os.path.realpath(e.path))
                continue
            if not e.is_dir(follow_symlinks=False):
                continue
            if regenerable:
                if dueno:
                    wts[dueno].append(e.path)
            elif d.count("/") - base < PROFUNDIDAD:
                bajar(e.path, dueno)

    bajar(raiz, "")
    return wts, apuntados


def borrables(wt: str, candidatos: list[str], git: list[str]) -> list[str]:
    """De los candidatos, los que git ignora y no tienen nada versionado."""
    if not candidatos:
        return []
    git = [*git, "-C", wt]
    rel = {os.path.relpath(c, wt): c for c in candidatos}
    ign = _correr([*git, "check-ignore", "-z", "--stdin"], inp="\0".join(rel))
    if ign.returncode not in (0, 1):
        return []
    ver = _correr([*git, "ls-files", "-z", "--", *rel])
    if ver.returncode:
        return []
    versionados = [v for v in ver.stdout.split("\0") if v]
    return [rel[r] for r in ign.stdout.split("\0")
            if r in rel and not any(v == r or v.startswith(r + "/") for v in versionados)]


def ultima_actividad(wt: str, candidatos: list[str], git: list[str]) -> float:
    """El index no sirve (un `git status` ajeno lo reescribe) y el ultimo commit tampoco: no ve
    lo que esta sin commitear. Se miran los movimientos de HEAD, los archivos tocados, los
    reportes de la caja y la fecha de las dependencias."""
    gd = _correr([*git, "-C", wt, "rev-parse", "--absolute-git-dir"]).stdout.strip()
    marcas = [_mtime(wt), _mtime(os.path.join(wt, ".git"))] + [_mtime(c) for c in candidatos]
    if gd:
        marcas += [_mtime(os.path.join(gd, "logs", "HEAD")), _mtime(os.path.join(gd, "HEAD"))]
    st = _correr([*git, "-C", wt, "status", "--porcelain", "-z", "--no-renames"])
    if st.returncode:
        return time.time()  # si git no contesta, se trata como recien usado
    marcas += [_mtime(os.path.join(wt, x[3:])) for x in st.stdout.split("\0") if len(x) > 3]
    caja = os.path.join(wt, ".caja")
    if os.path.isdir(caja):
        marcas += [_mtime(os.path.join(caja, x)) for x in os.listdir(caja) if x != MARCA]
    return max(marcas)


def medir(paths: list[str]) -> dict[str, int]:
    """MB por directorio."""
    out: dict[str, int] = {}
    grupos = [paths[i:i + 20] for i in range(0, len(paths), 20)]
    with ThreadPoolExecutor(4) as ex:
        for r in ex.map(lambda g: _correr(["du", "-sk", *g], timeout=600), grupos):
            for x in r.stdout.splitlines():
                kb, _, p = x.partition("\t")
                if kb.isdigit():
                    out[p] = int(kb) // 1024
    return out


def borrar(p: str, como: list[str]) -> str:
    """Borra como el dueno de los archivos, sin salir del filesystem. Devuelve el error, o vacio."""
    try:
        if not stat.S_ISDIR(os.lstat(p).st_mode):
            return "dejo de ser un directorio"
    except OSError as e:
        return str(e)
    # El cache de modulos de Go se escribe en solo lectura: sin esto rm no puede vaciarlo.
    _correr([*como, "find", p, "-type", "d", "!", "-perm", "-u+w", "-exec", "chmod", "u+w", "{}", "+"])
    un_fs = "-x" if sys.platform == "darwin" else "--one-file-system"
    r = _correr([*como, "rm", "-rf", un_fs, "--", p], timeout=900)
    return (r.stderr.strip() or "rm fallo")[:200] if r.returncode else ""


def _adentro(p: str, raiz: str) -> bool:
    return p == raiz or p.startswith(raiz.rstrip("/") + "/")


def _ocupado(wt: str, usados: list[str], wts) -> bool:
    """Alguien trabaja en wt, o en el worktree que lo contiene (un hilo con sus repos adentro)."""
    for u in usados:
        dueno = max((w for w in wts if _adentro(u, w)), key=len, default="")
        if dueno and (dueno == wt or _adentro(wt, dueno)):
            return True
    return False


def adelgazar(raices: list[str], dias: float, aplicar: bool, en_uso, como: list[str] | None = None,
              ahora: float | None = None, git: list[str] | None = None, de_cajas: str = "") -> dict:
    """en_uso() devuelve las rutas ocupadas ahora (cwd de procesos, montajes de contenedores), o
    None si no se pudo saber: ahi no se borra nada. `como` es el prefijo para borrar y `git` el
    comando de git, que en un nodo corre adentro de la caja."""
    como = como or []
    git = git or [*como, "env", "GIT_OPTIONAL_LOCKS=0", "git"]
    ahora = ahora or time.time()
    wts: dict[str, list[str]] = {}
    apuntados: set[str] = set()
    for r in raices:
        w, a = explorar(r, de_cajas)
        wts.update(w)
        apuntados |= a

    def mirar(wt: str):
        b = [p for p in borrables(wt, wts[wt], git) if not any(_adentro(x, p) for x in apuntados)]
        return wt, b, (ahora - ultima_actividad(wt, b, git)) / 86400 if b else 0

    with ThreadPoolExecutor(4) as ex:
        vistos = [v for v in ex.map(mirar, sorted(wts)) if v[1]]
    quietos = [(w, b, q) for w, b, q in vistos if q >= dias]
    mb = medir([p for _, b, _ in quietos for p in b])
    res: dict = {"dias": dias, "aplicado": aplicar, "mb": 0, "recientes": len(vistos) - len(quietos),
                 "ocupados": [], "fallos": [], "worktrees": []}
    usados = en_uso()
    if usados is None:
        res["fallos"].append({"path": "", "motivo": "no se pudo saber que worktrees estan en uso: no se borra"})
        usados, aplicar, res["aplicado"] = [], False, False
    visto = time.time()
    for wt, b, quieto in sorted(quietos, key=lambda x: -sum(mb.get(p, 0) for p in x[1])):
        if aplicar and time.time() - visto > 20:  # borrar tarda: se vuelve a mirar quien esta trabajando
            usados, visto = en_uso(), time.time()
            if usados is None:
                res["fallos"].append({"path": wt, "motivo": "no se pudo saber que esta en uso: se corto ahi"})
                break
        if _ocupado(wt, [os.path.realpath(u) for u in usados], wts):
            res["ocupados"].append(wt)
            continue
        hechos = []
        caja = os.path.join(wt, ".caja")
        if aplicar and os.path.isdir(caja) and any(os.path.basename(p) in EXIGEN_SETUP for p in b):
            _correr([*como, "touch", os.path.join(caja, MARCA)])  # antes de borrar: si se corta, avisa igual
        for p in b:
            motivo = borrar(p, como) if aplicar else ""
            if motivo:
                res["fallos"].append({"path": p, "motivo": motivo})
            else:
                hechos.append(p)
        total = sum(mb.get(p, 0) for p in hechos)
        res["mb"] += total
        res["worktrees"].append({"path": wt, "mb": total, "quietoDias": int(quieto), "dirs": len(hechos)})
    return res


def cwd_de_procesos() -> list[str] | None:
    """Para la maquina de una persona: la carpeta de trabajo de cada proceso (lsof)."""
    r = _correr(["lsof", "-d", "cwd", "-Fn"], timeout=60)
    return [x[1:] for x in r.stdout.splitlines() if x.startswith("n/")] or None
