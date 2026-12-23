#!/bin/bash
# Demo guiada de un agente continuo (simulacion): alta, eventos, turnos en contenedores reales
# sin red, aprobacion, plazo y auditoria. Nada sale a otro sistema. Usa un directorio temporal
# y al final borra solo los contenedores de sus propios agentes.
#   bash ops/demo-agente.sh [directorio-de-trabajo]
set -euo pipefail
export AGENT_BOX_CONF=/dev/null   # la demo no usa tu configuracion de boxd
REPO="$(cd "$(dirname "$0")/.." && pwd)"
D="${1:-$HOME/.cache/agent-box-demo}/agente"
IMG="${IMAGEN:-debian:bookworm-slim}"
ID="demo-$$"

command -v docker >/dev/null || { echo "Falta docker. Instalalo y volve a correr."; exit 1; }
docker info >/dev/null 2>&1 || { echo "Docker no responde. Abrilo (Docker Desktop o el servicio) y volve a correr."; exit 1; }
command -v go >/dev/null || { echo "Falta Go 1.22 o mas nuevo para compilar boxd."; exit 1; }
command -v python3 >/dev/null || { echo "Falta python3."; exit 1; }
docker image inspect "$IMG" >/dev/null 2>&1 || docker pull -q "$IMG" >/dev/null

# Los contenedores de los agentes de la demo (dos --filter label= se combinan con Y: uno por vez).
propios() { for a in "$ID" "$ID-lento"; do docker ps -aq --filter "label=agent-box.agente=$a"; done; }
limpiar() {
  propios | while read -r c; do docker rm -f "$c" >/dev/null 2>&1 || true; done
}
trap limpiar EXIT
rm -rf "$D"; mkdir -p "$D/estado"

# El "agente": un script de shell. Lee la entrada por stdin y propone acciones por stdout.
cat > "$D/turno.sh" <<'T'
entrada=$(cat)
rutas=$(tail -n +2 /proc/net/route | wc -l)
disco=$(touch /x 2>/dev/null && echo escribible || echo solo-lectura)
resumen="uid=$(id -u) rutas_de_red=$rutas disco=$disco ram=$(cat /sys/fs/cgroup/memory.max) variables_secretas=$(env | grep -ciE 'token|secret|pat=')"
case "$entrada" in
  *'"clave":"ticket-1"'*)
    printf '{"resumen":"%s","acciones":[{"tipo":"etiquetar","campos":{"ticket":"123","etiqueta":"urgente"}},{"tipo":"comentar","campos":{"ticket":"123","texto":"lo miro"}},{"tipo":"borrar","campos":{"ticket":"123"}}]}' "$resumen" ;;
  *) printf '{"resumen":"%s","acciones":[{"tipo":"etiquetar","campos":{"ticket":"123","etiqueta":"urgente"}}]}' "$resumen" ;;
esac
T

mandato() { # $1 = plazo en segundos, $2 = comando del turno
  python3 - "$IMG" "$1" "$2" <<'P'
import datetime, json, sys
vence = (datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(days=1)).strftime("%Y-%m-%dT%H:%M:%SZ")
print(json.dumps({"proposito": "demo", "duenio": "quien-corre-la-demo", "venceEn": vence, "cadenciaMin": 60,
  "turno": {"imagen": sys.argv[1], "cmd": ["/bin/sh", "-c", sys.argv[3]], "timeoutSec": int(sys.argv[2]), "memMb": 64, "cpus": 0.5, "pids": 64, "tmpMb": 8},
  "topes": {"turnosPorDia": 10, "accionesPorTurno": 5, "accionesPorDia": 10, "fallosSeguidos": 1, "eventosEnCola": 5, "avisosPorDia": 10, "rechazosPorDia": 10},
  "acciones": [{"tipo": "comentar", "modo": "ensayo", "porDia": 5, "campos": ["ticket", "texto"], "identidad": ["ticket"]},
               {"tipo": "etiquetar", "modo": "aprobar", "porDia": 5, "campos": ["ticket", "etiqueta"], "identidad": ["ticket", "etiqueta"]}]}))
P
}
printf '#!/bin/sh\ncat >> "%s/avisos.jsonl"\n' "$D" > "$D/avisar"; chmod +x "$D/avisar"

make -s -C "$REPO" build   # el Makefile sabe como linkear en macOS
b() { "$REPO/bin/boxd" --json --estado-dir "$D/estado" --docker --runtime "${RUNTIME:-runc}" --aviso-cmd "$D/avisar" "$@"; }
campo() { python3 -c "import json,sys; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }

echo "1. Alta del agente $ID y un evento."
mandato 60 "$(cat "$D/turno.sh")" > "$D/mandato.json"
b --aplicar agente alta --id "$ID" --mandato "$D/mandato.json" | campo "'   vence %s' % d['datos']['venceEn']"
echo '{"titulo":"no anda el login"}' > "$D/evento.json"
b agente evento --id "$ID" --clave ticket-1 --archivo "$D/evento.json" >/dev/null

echo "2. Un turno en un contenedor descartable, sin red ni montajes."
b --aplicar agente turno --id "$ID" > "$D/turno.json"
python3 - "$D/turno.json" <<'P'
import json, sys
r = json.load(open(sys.argv[1]))["datos"]["resultado"]
print("   lo que vio adentro:", r["resumen"])
for a in r["acciones"]:
    print("   propuso %-10s -> %s %s" % (a["tipo"], a["estado"], a.get("codigo", "")))
P
echo "   contenedores del agente que quedan: $(propios | wc -l | tr -d ' ')"

echo "3. La accion en modo aprobar espera a una persona, que aprueba ese contenido (por hash)."
read -r CLAVE HASH <<<"$(b agente estado --id "$ID" | campo "'%s %s' % (d['datos']['agentes'][0]['pendientes'][0]['clave'], d['datos']['agentes'][0]['pendientes'][0]['hash'])")"
(b agente aprobar --id "$ID" --accion "$CLAVE" --hash 0000 --quien demo || true) | campo "'   con otro hash: %s' % d['error']['codigo']"
b agente aprobar --id "$ID" --accion "$CLAVE" --hash "$HASH" --quien demo | campo "'   con el suyo: %s' % d['datos']['accion']['estado']"

echo "4. Otro turno propone lo mismo: no sale dos veces."
b --aplicar agente turno --id "$ID" | campo "'   %s' % [a['codigo'] for a in d['datos']['resultado']['acciones']]"

echo "5. Un turno colgado: pasa su plazo de 3 s, se borra el contenedor y el agente queda frenado."
mandato 3 "sleep 600" > "$D/lento.json"
b --aplicar agente alta --id "$ID-lento" --mandato "$D/lento.json" >/dev/null
(b --aplicar agente turno --id "$ID-lento" || true) | campo "'   resultado: %s' % d['error']['codigo']"
echo "   contenedores de la demo que quedan: $(propios | wc -l | tr -d ' ')"
(b --aplicar agente turno --id "$ID-lento" || true) | campo "'   siguiente turno: %s' % d['error']['codigo']"

echo "6. La auditoria es una cadena: se verifica, y una linea cambiada se nota."
b agente auditoria --id "$ID" | campo "'   ok=%s, %d lineas' % (d['ok'], d['datos']['lineas'])"
A="$D/estado/agentes/$ID/auditoria.jsonl"
python3 - "$A" <<'P'
import sys; p = sys.argv[1]; s = open(p).read(); open(p, "w").write(s.replace('"quien":"demo"', '"quien":"otro"', 1))
P
(b agente auditoria --id "$ID" || true) | campo "'   tras editarla: ok=%s, %s' % (d['ok'], d['error']['mensaje'])"

echo "7. Avisos que salieron:"
python3 - "$D/avisos.jsonl" <<'P'
import json, sys
for l in open(sys.argv[1]):
    a = json.loads(l); print("   %-9s %-12s %s" % (a["nivel"], a["causa"].split(":")[0], a["agente"]))
    if a["nivel"] == "decision": print("            " + a["texto"])
P
