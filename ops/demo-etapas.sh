#!/bin/bash
set -e
export AGENT_BOX_CONF=/dev/null   # the demo does not use your boxd configuration
REPO="$(cd "$(dirname "$0")/.." && pwd)"; D="${1:-$HOME/.cache/agent-box-demo}/etapas"
rm -rf "$D"; mkdir -p "$D/wt" "$D/estado"
(cd "$D/wt" && git init -q -b feature/1 . && git -c user.name=t -c user.email=t@t commit -q --allow-empty -m base)
cat > "$D/harness.json" <<'J'
{"gates":[{"name":"lint","cmd":"sleep 1; echo ok","hard":true},{"name":"e2e","cmd":"sleep 2; mkdir -p e2e && echo '{}' > e2e/report.json","hard":true}],
 "e2e":{"artifact":"e2e/report.json"},"prTarget":"main","branchPrefix":"feature/","prTitlePrefix":"[demo] ","tracker":{"provider":"azure","repo":"demo"}}
J
make -s -C "$REPO" build   # el Makefile sabe como linkear en macOS
BOXD="$REPO/bin/boxd"
b() { "$BOXD" --json --state-dir "$D/estado" "$@"; }
ver() { python3 -c 'import json,sys; c=json.load(sys.stdin)["datos"]["cajas"][0]; a=c.get("actividad") or {}; print(c["fase"], "|", a.get("etapa"), "|", a.get("detalle"), "|", a.get("archivos"))'; }
echo "How boxd infers what a box is doing. Each line: phase | stage | current file or gate | touched files by class"
b --apply box create --wi 1 --worktree "$D/wt" --config "$D/harness.json" --skip-preflight >/dev/null
echo "1 created    : $(b list --observe | ver)"
mkdir -p "$D/wt/src" "$D/wt/e2e"
echo a > "$D/wt/src/servicio.ts";              echo "2 code       : $(b list --observe | ver)"
sleep 1; echo a > "$D/wt/src/servicio.spec.ts"; echo "3 tests      : $(b list --observe | ver)"
sleep 1; echo a > "$D/wt/e2e/alta.spec.ts";     echo "4 e2e        : $(b list --observe | ver)"
b --apply publish --wi 1 > "$D/pub.json" &
sleep 0.6; echo "5 publishing : $(b list | ver)"
sleep 1.3; echo "6 publishing : $(b list | ver)"
echo "  (a second publish while the first one runs must answer en_curso)"
echo "  second publish at the same time: $(b --apply publish --wi 1 | python3 -c 'import json,sys; print(json.load(sys.stdin)["error"]["codigo"])')"
wait
python3 - "$D" <<'P'
import json,sys; D=sys.argv[1]
d=json.load(open(D+"/pub.json")); i=d["datos"]["informe"]
print("7 publish    : ok=%s phase=%s published=%s" % (d["ok"], i["fase"], i["publico"]))
print("  gates      :", [(g["nombre"], g["exit"], str(g["ms"])+" ms") for g in i["gates"]])
w=json.load(open(D+"/estado/1.json"))
print("  history    :", " > ".join(e["que"]+"="+e["valor"] for e in w["eventos"]))
P
