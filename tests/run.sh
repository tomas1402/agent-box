#!/usr/bin/env bash
# Tests livianos, sin Docker ni red: sintaxis bash, shellcheck (si esta) y unittest.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
fallos=0
# bash 3.2 (macOS): sin mapfile
SH=()
while IFS= read -r f; do SH+=("$f"); done < <(find . -path ./.git -prune -o \( -name '*.sh' -o -path ./host/orca-agent-shell -o -path ./host/orca-secret-set \) -type f -print | sort)
for f in "${SH[@]}"; do bash -n "$f" || { echo "bash -n FAIL: $f"; fallos=1; }; done
echo "bash -n: ${#SH[@]} files"
if command -v shellcheck >/dev/null 2>&1; then
  shellcheck -S warning "${SH[@]}" && echo "shellcheck: ok" || fallos=1
else
  echo "shellcheck: not installed (brew install shellcheck), skipped"
fi
# Todo lo que tiene shebang (y los Dockerfile) sale con LF en cualquier checkout (.gitattributes).
sin_lf=0
while IFS= read -r f; do
  if [ "$(head -c 2 "$f" 2>/dev/null)" = '#!' ] || [[ "$(basename "$f")" == Dockerfile* ]]; then
    case "$(git check-attr eol -- "$f")" in *": eol: lf") ;; *) echo "no eol=lf in .gitattributes: $f"; sin_lf=1 ;; esac
  fi
done < <(git ls-files)
[ "$sin_lf" = 0 ] && echo "gitattributes: scripts and Dockerfile have eol=lf" || fallos=1
python3 -m py_compile boxctl/boxctl host/agent-box-actualizar plugin/agent-box/mcp/boxctl_mcp.py && echo "py_compile: ok" || fallos=1
for j in .claude-plugin/marketplace.json plugin/agent-box/.claude-plugin/plugin.json plugin/agent-box/.mcp.json config/nodos.json.example docs/contrato.schema.json; do
  python3 -m json.tool "$j" >/dev/null || { echo "invalid JSON: $j"; fallos=1; }
done
python3 -m unittest discover -s tests -p 'test_*.py' || fallos=1
exit $fallos
