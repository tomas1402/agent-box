#!/bin/bash
# Guided demo: one real box in Docker, end to end, in a minute.
# Touches none of your repos and writes to no tracker: it uses a temporary directory
# and boxd's dry-run mode (--skip-preflight: there are no credentials to check here). At the end
# it removes the boxes it created.
#   bash ops/demo-caja.sh [work-directory]
set -euo pipefail
export AGENT_BOX_CONF=/dev/null   # the demo does not use your boxd configuration
REPO="$(cd "$(dirname "$0")/.." && pwd)"
D="${1:-$HOME/.cache/agent-box-demo}/caja"
IMG="${IMAGE:-debian:bookworm-slim}"

command -v docker >/dev/null || { echo "Docker is missing. Install it and run again."; exit 1; }
docker info >/dev/null 2>&1 || { echo "Docker is not responding. Start it (Docker Desktop or the service) and run again."; exit 1; }
command -v go >/dev/null || { echo "Go 1.22 or newer is required to build boxd."; exit 1; }
command -v python3 >/dev/null || { echo "python3 is missing."; exit 1; }

limpiar() { docker rm -f box-9001 box-9002 >/dev/null 2>&1 || true; }
trap limpiar EXIT
limpiar
rm -rf "$D"; mkdir -p "$D/wt" "$D/wt2" "$D/estado"

# El harness dice que gates corre el reloj. Aca hay uno solo, que ademas deja la evidencia de e2e.
cat > "$D/harness.json" <<'J'
{"gates":[{"name":"inside","cmd":"echo host=$(hostname) limit=$(cat /sys/fs/cgroup/memory.max); mkdir -p e2e && echo '{}' > e2e/report.json","hard":true}],
 "e2e":{"artifact":"e2e/report.json"},"prTarget":"main","branchPrefix":"feature/","prTitlePrefix":"[demo] ",
 "tracker":{"provider":"azure","repo":"demo","orgUrl":"https://dev.azure.com/example","project":"Demo"}}
J
make -s -C "$REPO" build   # el Makefile sabe como linkear en macOS
BOXD="$REPO/bin/boxd"
b() { "$BOXD" --json --state-dir "$D/estado" --docker --image "$IMG" --runtime "${RUNTIME:-runc}" "$@"; }
techo() { echo "$(( $(docker inspect -f '{{.HostConfig.Memory}}' "$1") / 1048576 )) MB"; }
campo() { python3 -c "import json,sys; d=json.load(sys.stdin); print(eval(sys.argv[1]))" "$1"; }

echo "1. Work item 9001 is admitted and its box is created (image $IMG)."
b --apply box create --wi 9001 --worktree "$D/wt" --config "$D/harness.json" --skip-preflight --title "Demo work item" | campo "'   box created: %s' % d['datos']['creada']"
echo "   RAM limit while editing: $(techo box-9001)"
echo "   credential variables inside the box: $(docker exec box-9001 env | grep -cE '_TOKEN=|_PAT=|SECRET' || true)"

echo "2. publish runs the gates INSIDE the box, with RAM raised for the run."
b --apply publish --wi 9001 > "$D/pub.json" || true
python3 - "$D" <<'P'
import json,sys; d=json.load(open(sys.argv[1]+"/pub.json")); i=d["datos"]["informe"]
print("   the gate saw:", i["gates"][0]["cola"].strip())
print("   RAM raised: %s, and lowered again: %s" % (i["memoria"]["subio"], i["memoria"]["bajo"]))
print("   result:", i.get("codigo") or "published", "(dry run: the gates returned zero and nothing was written anywhere)")
print("   what --output execute would have run:", " ".join(d["datos"]["argv"][1][:4]), "...")
P
echo "   RAM limit after the run: $(techo box-9001)"

echo "3. A box with a token in its environment does not publish: the clock checks it before running anything."
docker run -d --name box-9002 --label agent-box.wi=9002 -e GH_TOKEN=fake -v "$D/wt2:$D/wt2" --entrypoint sleep "$IMG" infinity >/dev/null
"$BOXD" --json --state-dir "$D/estado" --apply box create --wi 9002 --worktree "$D/wt2" --config "$D/harness.json" --skip-preflight >/dev/null
(b --apply publish --wi 9002 || true) | campo "'   result: %s, gates run: %d' % (d['error']['codigo'], len(d['datos']['informe']['gates'] or []))"

echo "4. The boxes are removed."
b --apply box remove --wi 9001 | campo "'   %s' % d['datos']"
limpiar
echo "   demo boxes left: $(docker ps -aq --filter name=box-900 | wc -l | tr -d ' ')"
echo
echo "Done. To watch them on the board while they run: make panel"
