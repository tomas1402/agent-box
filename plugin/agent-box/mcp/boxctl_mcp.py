#!/usr/bin/env python3
"""MCP server (stdio) for the agent box: a thin wrapper around `boxctl --json`.

It has no logic of its own: each tool builds argv, calls boxctl and returns the JSON envelope as is
(structuredContent) and as text. Contract errors come back with isError=true and the code.

A work item's path (create, step, verdict, publish) is deliberately not here: `boxd` enforces it
through the CLI, with exit codes. A tool that reimplemented those stages could skip them.

Destructive verbs (box-restart, clean --apply, firewall apply/remove, worker remove --apply) are
deliberately NOT exposed: a human, or an agent with the operator's explicit OK, runs them from the
CLI. `worker_alta` (create a worker) only creates with aplicar=true (apply).

Transport: JSON-RPC 2.0, one message per line on stdin/stdout (MCP stdio). No dependencies.
BOXCTL = path to boxctl (default: `boxctl` from PATH).
"""
from __future__ import annotations

import json
import os
import subprocess
import sys

PROTOCOLO = "2025-06-18"
BOXCTL = os.environ.get("BOXCTL", "boxctl")

NODO = {"type": "string", "description": "node from nodos.json (e.g. nodo-a, nodo-b)"}
TOOLS = {
    "box_estado": {
        "description": "Status of one node: host, box, capacity (workersCaben, suitesCaben), config drift.",
        "inputSchema": {"type": "object", "properties": {"nodo": NODO}, "required": ["nodo"]},
        "argv": lambda a: ["--nodo", a["nodo"], "estado"],
    },
    "box_nodos": {
        "description": "Status of all the pool's nodes in a single call.",
        "inputSchema": {"type": "object", "properties": {}},
        "argv": lambda a: ["nodos"],
    },
    "box_suites": {
        "description": "The node's test suite queue: slots by RAM, busy and free.",
        "inputSchema": {"type": "object", "properties": {"nodo": NODO}, "required": ["nodo"]},
        "argv": lambda a: ["--nodo", a["nodo"], "suites"],
    },
    "box_limpiar_plan": {
        "description": "Dry run of pruning: worktrees by bucket and which would be prunable. Deletes nothing.",
        "inputSchema": {"type": "object", "properties": {"nodo": NODO}, "required": ["nodo"]},
        "argv": lambda a: ["--nodo", a["nodo"], "limpiar"],
    },
    "box_logs": {
        "description": "The node's latest audited operations (JSON per line).",
        "inputSchema": {"type": "object", "properties": {"nodo": NODO, "n": {"type": "integer", "default": 30}},
                        "required": ["nodo"]},
        "argv": lambda a: ["--nodo", a["nodo"], "logs", "-n", str(int(a.get("n", 30)))],
    },
    "box_workers": {
        "description": "Workers (Orca worktrees) of all nodes with the status of their agents.",
        "inputSchema": {"type": "object", "properties": {}},
        "argv": lambda a: ["worker", "lista"],
    },
    "box_worker_alta": {
        "description": "Picks a node by capacity and creates the worktree in Orca. Without aplicar=true (apply) it only returns the plan.",
        "inputSchema": {"type": "object", "properties": {
            "repo": {"type": "string"}, "rama": {"type": "string"}, "wi": {"type": "string"},
            "nodo": {"type": "string", "default": "auto"}, "base": {"type": "string", "default": "origin/main"},
            "aplicar": {"type": "boolean", "default": False}}, "required": ["repo", "rama"]},
        "argv": lambda a: (["--nodo", a.get("nodo", "auto"), "worker", "alta", "--repo", a["repo"], "--rama", a["rama"],
                            "--base", a.get("base", "origin/main")]
                           + (["--wi", str(a["wi"])] if a.get("wi") else [])
                           + (["--aplicar"] if a.get("aplicar") else [])),
    },
}


def llamar(argv: list[str]) -> tuple[dict, bool]:
    try:
        r = subprocess.run([BOXCTL, "--json", *argv], capture_output=True, text=True, timeout=600)
    except FileNotFoundError:
        return {"ok": False, "error": {"codigo": "dependencia_faltante", "mensaje": f"{BOXCTL} not found"}}, True
    try:
        sobre = json.loads(r.stdout)
    except ValueError:
        sobre = {"ok": False, "error": {"codigo": "error_interno", "mensaje": (r.stderr or r.stdout)[-500:]}}
    return sobre, not sobre.get("ok", False)


def responder(id_, result=None, error=None) -> None:
    msg = {"jsonrpc": "2.0", "id": id_}
    msg["error" if error else "result"] = error or result
    sys.stdout.write(json.dumps(msg, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def manejar(m: dict) -> None:
    metodo, id_ = m.get("method"), m.get("id")
    if id_ is None:  # notificacion (p. ej. notifications/initialized): no se responde
        return
    if metodo == "initialize":
        responder(id_, {"protocolVersion": m.get("params", {}).get("protocolVersion", PROTOCOLO),
                        "capabilities": {"tools": {}},
                        "serverInfo": {"name": "agent-box", "version": "0.1.0"}})
    elif metodo == "ping":
        responder(id_, {})
    elif metodo == "tools/list":
        responder(id_, {"tools": [{"name": k, "description": v["description"], "inputSchema": v["inputSchema"]}
                                  for k, v in TOOLS.items()]})
    elif metodo == "tools/call":
        p = m.get("params", {})
        t = TOOLS.get(p.get("name"))
        if not t:
            responder(id_, error={"code": -32602, "message": f"tool desconocida: {p.get('name')}"})
            return
        try:
            argv = t["argv"](p.get("arguments") or {})
        except (KeyError, ValueError) as e:
            responder(id_, error={"code": -32602, "message": f"argumento faltante o invalido: {e}"})
            return
        sobre, es_error = llamar(argv)
        responder(id_, {"content": [{"type": "text", "text": json.dumps(sobre, ensure_ascii=False)}],
                        "structuredContent": sobre, "isError": es_error})
    else:
        responder(id_, error={"code": -32601, "message": f"metodo no soportado: {metodo}"})


def main() -> None:
    for linea in sys.stdin:
        linea = linea.strip()
        if not linea:
            continue
        try:
            manejar(json.loads(linea))
        except ValueError:
            responder(None, error={"code": -32700, "message": "JSON invalido"})


if __name__ == "__main__":
    main()
