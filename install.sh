#!/usr/bin/env bash
# Idempotent installer for an agent box node. Runs ON the node, as root.
#
#   sudo ./install.sh --node <name>                  (= --check) only reports, writes nothing
#   sudo ./install.sh --node <name> --apply          installs/updates what differs, with backup
#   sudo ./install.sh --node <name> --apply --recreate-box   also recreates the box (only with no agents)
#
# <name> is any valid name ([a-z0-9-]+) with a config/box.env.<name>.example in the repo
# (included examples: nodo-a, nodo-b).
#
# Copy the repo to the node from the Mac (no git on the node):
#   rsync -a --delete ./ nodo-a-admin:/tmp/agent-box/ && ssh nodo-a-admin sudo /tmp/agent-box/install.sh --node nodo-a
#
# What --apply does (each step is skipped if already the same):
#   1. /etc/agent-box/box.env: creates it from config/box.env.<node>.example if it does NOT exist. If it
#      exists, it is never overwritten (it belongs to the operator): shows the diff against the example.
#   2. Binaries and scripts (boxctl, orca-agent-shell, orca-secret-set, agent-box-egress, systemd
#      units, allowlist): backup of the previous one in /root/backups-agent-box/<ts>/ and replacement.
#   3. Docker network NETWORK with a fixed subnet and bridge name (for the firewall).
#   4. ORCA_STATE (persistent ~/.orca of the box), owned by agent.
#   5. Files for the inside of the box in $WORKSPACE/.agent-box/caja (gate-lock and the hooks);
#      activated with caja/instalar-en-caja.sh, a separate step (see docs/deployment.md).
#   6. Timers: agent-box-mantenimiento (04:00) and agent-box-egress-refresh, GC and watchdog.
#   7. --auto-update: enables the timer that installs every new boxd and boxctl version on its own
#      (off by default; see docs/deployment.md).
#   8. --recreate-box: boxctl box-restart (refuses with live agents: exit 6).
# It does NOT: apply the firewall (its own step with auto-rollback), touch secrets, build the image,
# touch host networking, iptables INPUT/OUTPUT, or other host applications.
set -euo pipefail

REPO="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
NODO=""; MODO=check; RECREAR=0; AUTO=0
while [ $# -gt 0 ]; do
  case "$1" in
    --node) NODO="${2:?node name}"; shift 2 ;;
    --check|--dry-run) MODO=check; shift ;;
    --apply) MODO=apply; shift ;;
    --recreate-box) RECREAR=1; shift ;;
    --auto-update) AUTO=1; shift ;;
    -h|--help) sed -n '2,28p' "$0"; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
[[ "$NODO" =~ ^[a-z0-9-]+$ ]] || { echo "missing --node <name> (only [a-z0-9-])" >&2; exit 2; }
CONF="${BOX_ENV_FILE:-/etc/agent-box/box.env}"
# A box.env from before the English names would leave the firewall and the GC without values. Stop before
# touching anything: the node keeps running the version it has.
if [ -f "$CONF" ]; then
  viejas=$(grep -oE '^[[:space:]]*(export[[:space:]]+)?(NODO|RED|RED_SUBNET|RED_BRIDGE|LAN_BLOQUEADA|AGENTE_GB|RESERVA_GB|GC_HUERFANO_MIN|MEM_ALERTA_PCT|MEM_CORTE_PCT|GC_TMP_DIAS|GC_CACHE_DIAS|GC_DISCO_PCT|ALERTA_CMD|ALERTA_REPETIR_MIN|GC_APLICAR)=' "$CONF" | tr -d '= \t' | sed 's/^export//' | paste -sd' ' - || true)
  if [ -n "$viejas" ]; then
    echo "$CONF still uses old key names: $viejas" >&2
    echo "Rename them as in config/box.env.nodo-a.example and run this again. Nothing was changed." >&2
    exit 2
  fi
  gc=$(sed -nE 's/^[[:space:]]*(export[[:space:]]+)?GC_APPLY=//p' "$CONF" | tail -1 | tr -d "\"' \t")
  if [ -n "$gc" ] && [ "$gc" != --apply ]; then
    echo "$CONF: GC_APPLY must be empty or --apply, not $gc: the watchdog would fail on every run. Nothing was changed." >&2
    exit 2
  fi
fi
BOXD_CONF="${BOXD_CONF_FILE:-/etc/agent-box/boxd.conf}"
if [ -f "$BOXD_CONF" ]; then
  viejas=$(grep -oE '^[[:space:]]*(aplicar|caja-cpus|caja-pids|cola-max-min|contenedor-clon|edicion-mb|enfriar-min|estado-dir|gates-paralelos|herramientas|imagen|margen-mb|nodo|pesado-mb|presupuesto-mb|push-como|raiz-worktrees|red|salida|usuario|vivas)[[:space:]]*=|^[[:space:]]*output[[:space:]]*=.*(ejecutar|registro).*|^[[:space:]]*push-as[[:space:]]*=.*actual.*' "$BOXD_CONF" | tr -d ' \t' | paste -sd' ' - || true)
  if [ -n "$viejas" ]; then
    echo "$BOXD_CONF still uses old names, and boxd would not start: $viejas" >&2
    echo "Rename them as listed in boxd help and run this again. Nothing was changed." >&2
    exit 2
  fi
fi
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }

TS=$(date +%Y%m%d-%H%M%S)
BK=/root/backups-agent-box/$TS
EJEMPLO="$REPO/config/box.env.$NODO.example"
[ -f "$EJEMPLO" ] || { echo "$EJEMPLO does not exist (copy config/box.env.nodo-a.example under that name)" >&2; exit 2; }
cambios=0; avisos=0

paso() { printf '\n== %s\n' "$*"; }
info() { printf '  %s\n' "$*"; }
aviso() { printf '  WARNING: %s\n' "$*"; avisos=$((avisos+1)); }
hacer() {  # hacer "<description>" cmd...
  local d="$1"; shift
  if [ "$MODO" = apply ]; then "$@"; info "done: $d"; else info "would: $d"; fi
  cambios=$((cambios+1))
}
respaldar() { [ -e "$1" ] || return 0; mkdir -p "$BK$(dirname "$1")"; cp -a "$1" "$BK$1"; }

paso "0. Prerequisites ($NODO, mode $MODO)"
grep -q 'VERSION_ID="24.04"' /etc/os-release 2>/dev/null || aviso "not Ubuntu 24.04"
for b in docker python3 jq curl ipset iptables getent sha256sum systemd-run rsync; do
  command -v "$b" >/dev/null 2>&1 && info "ok $b" || aviso "missing $b (apt install)"
done
id agent >/dev/null 2>&1 && info "ok user agent (uid $(id -u agent))" || aviso "missing user agent"

paso "1. box.env (single source of limits)"
if [ -f "$CONF" ]; then
  info "$CONF exists: not overwritten"
  diff -u "$EJEMPLO" "$CONF" | sed 's/^/    /' || true
else
  hacer "create $CONF from $(basename "$EJEMPLO") (check MEM_GB before recreating the box)" \
    install -D -m 644 "$EJEMPLO" "$CONF"
fi
if [ -f "$CONF" ]; then
  # shellcheck disable=SC1090
  . "$CONF"
else
  # shellcheck disable=SC1090
  . "$EJEMPLO"
fi
if [ "$RUNTIME" = runsc ]; then
  docker info --format '{{json .Runtimes}}' 2>/dev/null | grep -q runsc && info "ok runsc runtime registered in docker" \
    || aviso "runsc not registered in docker (install gVisor: runsc install && systemctl restart docker)"
fi
[ -e /etc/orca-agent/box.env ] && info "old box.env (/etc/orca-agent/box.env) is unused; delete it after validating"

paso "2. Binaries, scripts and units"
instalar() {  # instalar <source-in-repo> <destination> <mode>
  local src="$REPO/$1" dst="$2" modo="$3"
  if [ -f "$dst" ] && cmp -s "$src" "$dst"; then info "same    $dst"; return 0; fi
  [ -f "$dst" ] && info "differs $dst" || info "missing $dst"
  if [ "$MODO" = apply ]; then respaldar "$dst"; fi
  hacer "install $dst" install -D -m "$modo" "$src" "$dst"
}
instalar boxctl/boxctl                      /usr/local/bin/boxctl 755
for m in "$REPO"/boxctl/*.py; do instalar "boxctl/$(basename "$m")" "/usr/local/bin/$(basename "$m")" 644; done
instalar host/orca-agent-shell              /usr/local/bin/orca-agent-shell 755
instalar host/orca-secret-set               /usr/local/bin/orca-secret-set 755
instalar host/agent-box-actualizar          /usr/local/bin/agent-box-actualizar 755
[ -f /etc/agent-box/actualizar.conf ] || instalar config/actualizar.conf.example /etc/agent-box/actualizar.conf 644
instalar host/firewall/agent-box-egress.sh  /usr/local/sbin/agent-box-egress 750
instalar config/egress-allowlist.txt        /etc/agent-box/egress-allowlist.txt 644
for u in "$REPO"/host/systemd/*; do instalar "host/systemd/$(basename "$u")" "/etc/systemd/system/$(basename "$u")" 644; done
touch_log() { touch /var/log/agent-box.jsonl; chmod 640 /var/log/agent-box.jsonl; }
[ -f /var/log/agent-box.jsonl ] || hacer "create /var/log/agent-box.jsonl" touch_log

paso "3. Box docker network ($NETWORK, $NETWORK_SUBNET, bridge $NETWORK_BRIDGE)"
if docker network inspect "$NETWORK" >/dev/null 2>&1; then
  sub=$(docker network inspect -f '{{range .IPAM.Config}}{{.Subnet}}{{end}}' "$NETWORK")
  [ "$sub" = "$NETWORK_SUBNET" ] && info "ok network $NETWORK" || aviso "network $NETWORK exists with subnet $sub (box.env says $NETWORK_SUBNET)"
else
  hacer "create network $NETWORK" docker network create --driver bridge --subnet "$NETWORK_SUBNET" \
    -o "com.docker.network.bridge.name=$NETWORK_BRIDGE" "$NETWORK"
fi

paso "4. Persistent ~/.orca ($ORCA_STATE)"
if [ -d "$ORCA_STATE" ]; then info "ok $ORCA_STATE"; else
  hacer "create $ORCA_STATE (agent, 700)" install -d -m 700 -o agent -g agent "$ORCA_STATE"
fi

if [ -n "${CLAUDE_STATE:-}" ]; then
  if [ -d "$CLAUDE_STATE" ]; then info "ok $CLAUDE_STATE (persistent ~/.claude)"; else
    hacer "create $CLAUDE_STATE (agent, 700; seeded from the live box)" \
      install -d -m 700 -o agent -g agent "$CLAUDE_STATE"
  fi
fi

paso "5. Files for the inside of the box ($WORKSPACE/.agent-box/caja)"
DST="$WORKSPACE/.agent-box/caja"
if [ -d "$DST" ] && diff -rq "$REPO/caja" "$DST" >/dev/null 2>&1; then info "same $DST"; else
  copiar_caja() { install -d -o agent -g agent "$WORKSPACE/.agent-box"; rm -rf "$DST"; cp -a "$REPO/caja" "$DST"; chown -R agent:agent "$DST"; }  # sin rsync: no hace falta en el nodo
  hacer "copy caja/ to $DST" copiar_caja
fi

paso "6. Timers"
# Los del GC arrancan en dry-run (GC_APPLY vacio en box.env): solo leen ps y escriben la bitacora.
TIMERS="agent-box-mantenimiento.timer agent-box-egress-refresh.timer agent-box-gc.timer agent-box-gc-disco.timer agent-box-vigia.timer agent-box-enfriar.timer"
recargar() { systemctl daemon-reload; # shellcheck disable=SC2086
  systemctl enable --now $TIMERS; }
todos=1; for t in $TIMERS; do systemctl is-enabled "$t" >/dev/null 2>&1 || todos=0; done
if [ "$todos" = 1 ]; then
  info "ok timers enabled"; [ "$MODO" = apply ] && systemctl daemon-reload
else hacer "enable agent-box-* timers (GC in $( grep -q '^GC_APPLY=--apply' "$CONF" 2>/dev/null && echo APPLY || echo dry-run) mode)" recargar; fi

if systemctl is-enabled agent-box-actualizar.timer >/dev/null 2>&1; then info "ok automatic update enabled"
elif [ "$AUTO" = 1 ]; then hacer "enable automatic update" systemctl enable --now agent-box-actualizar.timer
else info "automatic update disabled (pass --auto-update)"; fi
[ -f /etc/agent-box/firmantes ] || aviso "missing /etc/agent-box/firmantes: without the publisher's key no new version is installed (docs/deployment.md)"

paso "7. Box"
if [ "$RECREAR" = 1 ]; then
  if [ "$MODO" = apply ]; then
    /usr/local/bin/boxctl box-restart || { echo "  box-restart refused or failed (see above); nothing else was touched" >&2; exit 6; }
  else info "would: boxctl box-restart (refuses if there are live agents)"; fi
else
  info "not recreating (pass --recreate-box); see drift with: sudo boxctl status"
fi
if [ -x /usr/local/bin/boxctl ] && [ -f "$CONF" ]; then
  /usr/local/bin/boxctl --json status 2>/dev/null | python3 -c '
import json,sys
d=json.load(sys.stdin)
if not d.get("ok"): print("  status:", d.get("error")); sys.exit()
for x in d["datos"]["deriva"]: print("  drift:", x["campo"], "expected", x["esperado"], "actual", x["actual"])
print("  capacity:", d["datos"]["capacidad"])' || true
fi

paso "Summary"
info "mode $MODO: $cambios change(s) $( [ "$MODO" = check ] && echo pending || echo applied ), $avisos warning(s)"
[ "$MODO" = apply ] && [ -d "$BK" ] && info "backup: $BK (rollback: copy back + systemctl daemon-reload)"
exit 0
