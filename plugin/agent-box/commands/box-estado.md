---
description: Status and capacity of all the agent box nodes ("estado de la box", "cómo están los nodos")
---
Run `boxctl --json nodes` (or the MCP tool `box_nodos`) and answer with a table: node, reachable, box memory
used/limit, agents, workersCaben (workers that fit), suitesCaben (suites that fit), deriva (config drift,
count). First line: whether there is room for one more worker and on which node. If a node returns an error,
give the code and message.
