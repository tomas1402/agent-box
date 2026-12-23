#!/usr/bin/env bash
# agent-box-egress — egress allowlist for the agent box, applied ON THE HOST.
#
# Pattern from the official Claude Code devcontainer (.devcontainer/init-firewall.sh: ipset hash:net
# + api.github.com/meta ranges + resolved domains + example.com/api.github.com verification),
# with two deliberate differences:
#   1. It applies to the host's DOCKER-USER chain, only for traffic ENTERING from the box bridge
#      (NETWORK_BRIDGE). It does not touch the host's INPUT or OUTPUT: admin ssh, wifi and the other
#      applications and VPNs on the host stay the same. So it cannot lock anyone out of the node.
#   2. It cuts the LAN, CGNAT/Tailscale (100.64/10) and link-local/metadata before the allowlist.
#
#   agent-box-egress apply [--deadman SEC]     builds ipset + chain; schedules an auto-rollback
#   agent-box-egress confirm                   cancels the auto-rollback (after verifying)
#   agent-box-egress verify                    probes from INSIDE the box
#   agent-box-egress refresh                   reloads the IPs (timer every 30 min; atomic ipset swap)
#   agent-box-egress remove                    removes the jump and the chain (full rollback)
#   agent-box-egress status                    shows rules and set size
#
# Config source: /etc/agent-box/box.env (NETWORK_BRIDGE, DNS, BLOCKED_LAN) and
# /etc/agent-box/egress-allowlist.txt (one domain per line).
set -euo pipefail
IFS=$'\n\t'

CONF=/etc/agent-box/box.env
ALLOW=/etc/agent-box/egress-allowlist.txt
CADENA=AGENT-BOX-EGRESS
SET=agent-box-egress
BOX=orca-agent-box

[ "$(id -u)" = 0 ] || { echo "run as root" >&2; exit 1; }
# shellcheck disable=SC1090
. "$CONF"
: "${NETWORK_BRIDGE:?box.env has no NETWORK_BRIDGE}"
BLOCKED_LAN="${BLOCKED_LAN:-10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,169.254.0.0/16}"
DNS="${DNS:-1.1.1.1,9.9.9.9}"

es_cidr() { [[ "$1" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}(/[0-9]{1,2})?$ ]]; }

llenar_set() {
  local destino="$1" gh cidr dom ip n=0
  ipset create "$destino" hash:net -exist
  ipset flush "$destino"
  gh=$(curl -fsS --max-time 20 https://api.github.com/meta) || { echo "ERROR: could not read api.github.com/meta" >&2; return 1; }
  echo "$gh" | jq -e '.web and .api and .git' >/dev/null || { echo "ERROR: incomplete GitHub meta" >&2; return 1; }
  while read -r cidr; do
    es_cidr "$cidr" || continue            # descarta IPv6 (la red de la caja es solo IPv4)
    ipset add "$destino" "$cidr" -exist; n=$((n+1))
  done < <(echo "$gh" | jq -r '(.web + .api + .git + .packages)[]')
  while read -r dom; do
    dom="${dom%%#*}"; dom="${dom// /}"; [ -n "$dom" ] || continue
    # getent sale 2 si el dominio no resuelve; con pipefail eso abortaba el script
    # entero y la caja quedaba sin firewall al boot.
    ips=$(getent ahostsv4 "$dom" 2>/dev/null | awk '{print $1}' | sort -u || true)
    [ -n "$ips" ] || { echo "WARNING: cannot resolve $dom" >&2; continue; }
    while read -r ip; do es_cidr "$ip" && ipset add "$destino" "$ip" -exist && n=$((n+1)); done <<<"$ips"
  done < "$ALLOW"
  echo "set $destino: $n entries"
}

armar_cadena() {
  local d red
  iptables -N "$CADENA" 2>/dev/null || true
  iptables -F "$CADENA"
  iptables -A "$CADENA" -m conntrack --ctstate ESTABLISHED,RELATED -j RETURN
  IFS=',' read -ra _dns <<<"$DNS"
  for d in "${_dns[@]}"; do
    iptables -A "$CADENA" -d "$d" -p udp --dport 53 -j RETURN
    iptables -A "$CADENA" -d "$d" -p tcp --dport 53 -j RETURN
  done
  IFS=',' read -ra _lan <<<"$BLOCKED_LAN"
  for red in "${_lan[@]}"; do iptables -A "$CADENA" -d "$red" -j REJECT --reject-with icmp-admin-prohibited; done
  iptables -A "$CADENA" -m set --match-set "$SET" dst -j RETURN
  iptables -A "$CADENA" -j REJECT --reject-with icmp-admin-prohibited
  # Salto unico desde DOCKER-USER, solo para lo que entra por el bridge de la caja.
  iptables -C DOCKER-USER -i "$NETWORK_BRIDGE" -j "$CADENA" 2>/dev/null || iptables -I DOCKER-USER 1 -i "$NETWORK_BRIDGE" -j "$CADENA"
}

quitar() {
  while iptables -C DOCKER-USER -i "$NETWORK_BRIDGE" -j "$CADENA" 2>/dev/null; do iptables -D DOCKER-USER -i "$NETWORK_BRIDGE" -j "$CADENA"; done
  iptables -F "$CADENA" 2>/dev/null || true
  iptables -X "$CADENA" 2>/dev/null || true
  echo "egress: rules removed (the box has unrestricted egress again)"
}

en_caja() { docker exec "$BOX" bash -c "$1" >/dev/null 2>&1; }

verificar() {
  local fallos=0
  if en_caja 'curl -fsS --max-time 5 https://example.com'; then echo "FAIL: example.com responds"; fallos=1; else echo "ok example.com blocked"; fi
  if en_caja 'curl -fsS --max-time 8 https://api.github.com/zen'; then echo "ok api.github.com"; else echo "FAIL: api.github.com"; fallos=1; fi
  if en_caja 'curl -sS --max-time 8 -o /dev/null https://api.anthropic.com'; then echo "ok api.anthropic.com"; else echo "FAIL: api.anthropic.com"; fallos=1; fi
  if en_caja 'curl -sS --max-time 8 -o /dev/null https://dev.azure.com'; then echo "ok dev.azure.com"; else echo "FAIL: dev.azure.com"; fallos=1; fi
  if en_caja 'curl -sS --max-time 8 -o /dev/null https://registry.npmjs.org'; then echo "ok registry.npmjs.org"; else echo "FAIL: registry.npmjs.org"; fallos=1; fi
  local gw; gw=$(ip route | awk '/default/{print $3; exit}')
  if en_caja "timeout 4 bash -c '</dev/tcp/$gw/80'"; then echo "FAIL: LAN reachable ($gw:80)"; fallos=1; else echo "ok LAN blocked ($gw)"; fi
  if en_caja 'getent hosts github.com'; then echo "ok DNS from the box"; else echo "FAIL: DNS from the box"; fallos=1; fi
  return $fallos
}

case "${1:-}" in
  apply)
    deadman=600; [ "${2:-}" = --deadman ] && deadman="${3:?seconds}"
    llenar_set "$SET"
    armar_cadena
    # Auto-rollback: si nadie confirma en $deadman s, se quitan las reglas solas.
    systemctl stop agent-box-egress-deadman.timer 2>/dev/null || true
    systemd-run --unit agent-box-egress-deadman --on-active="${deadman}s" /usr/local/sbin/agent-box-egress remove >/dev/null
    echo "egress applied; auto-rollback in ${deadman}s unless 'agent-box-egress confirm'"
    ;;
  confirm)
    systemctl stop agent-box-egress-deadman.timer 2>/dev/null || true
    echo "egress confirmed (no auto-rollback)"
    ;;
  refresh)
    iptables -nL "$CADENA" >/dev/null 2>&1 || { echo "egress not applied: nothing to refresh"; exit 0; }
    llenar_set "$SET-nuevo"
    ipset swap "$SET-nuevo" "$SET"
    ipset destroy "$SET-nuevo"
    echo "egress refreshed"
    ;;
  verify) verificar ;;
  remove) quitar ;;
  status)
    iptables -nvL "$CADENA" 2>/dev/null || echo "chain $CADENA missing"
    ipset list "$SET" -terse 2>/dev/null || echo "set $SET missing"
    systemctl list-timers agent-box-egress-deadman.timer --no-pager 2>/dev/null | sed -n 2p || true
    ;;
  *) sed -n '2,21p' "$0"; exit 2 ;;
esac
