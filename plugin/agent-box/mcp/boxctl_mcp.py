#!/usr/bin/env python3
"""MCP server (stdio) of the agent box: a thin wrapper around `boxctl --json`.

No logic of its own: each tool builds argv, calls boxctl and returns the JSON envelope as is
(structuredContent) and as text. Contract errors come back with isError=true and the code.

The path of a work item (create, step, verdict, publish) is deliberately not here: `boxd` enforces
it through the CLI, with exit codes. A tool that reimplemented those stages could skip them.

Destructive verbs are deliberately NOT exposed (box-restart, clean --apply, firewall apply/remove,
worker remove --apply): a human runs them, or an agent with the operator's explicit OK, through
the CLI. `box_worker_create` only creates with apply=true.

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
    "box_status": {
        "description": "Status of a node: host, box, capacity (workersCaben, suitesCaben), config drift.",
        "inputSchema": {"type": "object", "properties": {"node": NODO}, "required": ["node"]},
        "argv": lambda a: ["--node", a["node"], "status"],
    },
    "box_nodes": {
        "description": "Status of every node in the pool in a single call.",
        "inputSchema": {"type": "object", "properties": {}},
        "argv": lambda a: ["nodes"],
    },
    "box_suites": {
        "description": "Test suite queue of the node: slots by RAM, busy and free.",
        "inputSchema": {"type": "object", "properties": {"node": NODO}, "required": ["node"]},
        "argv": lambda a: ["--node", a["node"], "suites"],
    },
    "box_clean_plan": {
        "description": "Dry run of the pruning: worktrees by bucket and which ones could be pruned. Deletes nothing.",
        "inputSchema": {"type": "object", "properties": {"node": NODO}, "required": ["node"]},
        "argv": lambda a: ["--node", a["node"], "clean"],
    },
    "box_logs": {
        "description": "Latest audited operations of the node (JSON per line).",
        "inputSchema": {"type": "object", "properties": {"node": NODO, "n": {"type": "integer", "default": 30}},
                        "required": ["node"]},
        "argv": lambda a: ["--node", a["node"], "logs", "-n", str(int(a.get("n", 30)))],
    },
    "box_workers": {
        "description": "Workers (Orca worktrees) of every node with the state of their agents.",
        "inputSchema": {"type": "object", "properties": {}},
        "argv": lambda a: ["worker", "list"],
    },
    "box_worker_create": {
        "description": "Picks a node by capacity and creates the worktree in Orca. Without apply=true it only returns the plan.",
        "inputSchema": {"type": "object", "properties": {
            "repo": {"type": "string"}, "branch": {"type": "string"}, "wi": {"type": "string"},
            "node": {"type": "string", "default": "auto"}, "base": {"type": "string", "default": "origin/main"},
            "apply": {"type": "boolean", "default": False}}, "required": ["repo", "branch"]},
        "argv": lambda a: (["--node", a.get("node", "auto"), "worker", "create", "--repo", a["repo"], "--branch", a["branch"],
                            "--base", a.get("base", "origin/main")]
                           + (["--wi", str(a["wi"])] if a.get("wi") else [])
                           + (["--apply"] if a.get("apply") else [])),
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
            responder(id_, error={"code": -32602, "message": f"unknown tool: {p.get('name')}"})
            return
        try:
            args = p.get("arguments") or {}
            extra = sorted(set(args) - set(t["inputSchema"]["properties"]))
            if extra:
                raise ValueError("unknown: " + ", ".join(extra))
            argv = t["argv"](args)
        except (KeyError, ValueError) as e:
            responder(id_, error={"code": -32602, "message": f"missing or invalid argument: {e}"})
            return
        sobre, es_error = llamar(argv)
        responder(id_, {"content": [{"type": "text", "text": json.dumps(sobre, ensure_ascii=False)}],
                        "structuredContent": sobre, "isError": es_error})
    else:
        responder(id_, error={"code": -32601, "message": f"unsupported method: {metodo}"})


def main() -> None:
    for linea in sys.stdin:
        linea = linea.strip()
        if not linea:
            continue
        try:
            manejar(json.loads(linea))
        except ValueError:
            responder(None, error={"code": -32700, "message": "invalid JSON"})


if __name__ == "__main__":
    main()
