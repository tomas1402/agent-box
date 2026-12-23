---
name: operar-box
description: Use when operating the agent box (nodes such as nodo-a and nodo-b) — checking whether a node is healthy, how much capacity is left, picking a node for a worker, viewing the suite queue, freeing disk, restarting the box or reading the audit log. Everything goes through boxctl. Also triggers on Spanish requests such as "cómo está el nodo", "liberá disco", "reiniciá la caja".
---

# Operate the agent box

Everything goes through `boxctl` (contract in `docs/contract.md` of the agent-box repo). From the operator's
machine, node verbs take `--node <name>` and are forwarded over ssh. Always use `--json` and decide based on
`ok` and `error.codigo` (error code), never on the text.

| I want | Command |
|---|---|
| What is being worked on, in which repo, tracking | `boxctl panel --serve` (http://127.0.0.1:4319) or `boxctl --json panel` |
| Health and capacity of the whole pool | `boxctl --json nodes` |
| One node (config drift included) | `boxctl --json --node nodo-a status` |
| Suite queue | `boxctl --json --node nodo-a suites` |
| Where to launch a worker | `boxctl --json worker create --repo <r> --branch <b>` (plan) and then `--apply` |
| Prune worktrees | `boxctl --json --node nodo-a clean` (dry run) → read the buckets → `clean --apply` |
| Restart the box | `boxctl --json --node nodo-a box-restart` (if there are agents: `caja_ocupada`, exit 6) |
| Audit log | `boxctl --json --node nodo-a logs -n 50` |

## Rules
- `caja_ocupada` (box busy): do NOT retry with `--force` without the operator's explicit OK: it kills the live agents.
- `capacidad_insuficiente` (not enough capacity): do not launch; report each node's `capacidad` and wait.
- `deriva` (drift) not empty in `status`: the box does not match box.env. It is fixed with `box-restart`
  when there are no agents; tell the operator in one line.
- Firewall (`firewall apply`): only with the operator's OK; it auto-rolls back until `firewall confirm`,
  which comes AFTER `firewall verify` is green.
- Never paste secrets. Secrets go through `orca-secret-set` on the host, value via stdin.
