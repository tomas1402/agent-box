# Contribuir

1. `make test` tiene que pasar. No necesita Docker ni red. Si en macOS `go test` a mano falla con
   `missing LC_UUID`, agregá `-ldflags=-linkmode=external` (el `Makefile` ya lo hace).
2. Si tocás `boxd`, corré también `make demo` (necesita Docker).
3. Un cambio de comportamiento entra con su test. En `boxd` van junto al código (`*_test.go`); en
   `boxctl`, en `tests/`.
4. `boxctl` tiene un contrato JSON versionado (`docs/contrato.md` y `docs/contrato.schema.json`).
   Agregar campos o verbos no lo rompe; cambiar el significado de uno existente, sí.
5. Mensajes de commit en español, en presente, diciendo qué cambia para quien usa la herramienta.

El código y los mensajes están en español. Los issues y PRs pueden ir en español o en inglés.

## Agnóstico siempre

agent-box no conoce ningún despliegue concreto. En el código, los tests, los docs, los commits y los
PRs no van nombres de empresas, clientes, repos, máquinas, direcciones internas ni números de tickets
reales: se usan `nodo-a`, `mi-org/mi-repo` o el work item `123`. Lo propio de cada uno vive afuera del
repo, en `/etc/agent-box/`, `~/.config/agent-box/` y su harness.
