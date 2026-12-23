#!/usr/bin/env bash
# Compila, firma y publica una version. Lo corre una persona, con la llave de firma en su maquina.
#   ops/publicar.sh v1.2.3            muestra lo que entra desde la ultima version firmada
#   ops/publicar.sh v1.2.3 <commit>   lo mismo desde ese commit; solo para la primera que se firma
# La llave es ~/.ssh/agent-box-release, o la que diga LLAVE_RELEASE. Ver docs/despliegue.md.
#
# Nada de lo que dice GitHub se da por bueno: quien tome la cuenta puede mover tags y crear versiones.
set -euo pipefail
cd "$(dirname "$0")/.."
no() { echo "publicar: $*" >&2; exit 1; }
# Autores y mensajes los escribe cualquiera: sin esto un commit podria borrar su linea de la pantalla.
limpio() { LC_ALL=C tr -d '\000-\010\013-\037\177' | LC_ALL=C sed $'s/\xc2[\x80-\x9f]//g'; }
V=${1:-}
DESDE=${2:-}
FIRMA=agent-box-release
LLAVE=${LLAVE_RELEASE:-$HOME/.ssh/agent-box-release}
[[ "$V" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "uso: $0 vX.Y.Z [commit]" >&2; exit 2; }
[ -f "$LLAVE" ] && [ -f "$LLAVE.pub" ] || no "falta la llave $LLAVE"
REPO=$(git config --get remote.origin.url | sed -E 's#^(https://github\.com/|git@github\.com:)##; s#\.git$##')
[[ "$REPO" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || no "origin no es un repo de GitHub"

tmp=$(mktemp -d)
raiz=$PWD
trap 'cd "$raiz"; git worktree remove --force "$tmp/fuente" 2>/dev/null || true; rm -r "${tmp:?}"' EXIT
echo "$FIRMA namespaces=\"$FIRMA\" $(cat "$LLAVE.pub")" > "$tmp/firmantes"
firmado() { ssh-keygen -Y verify -f "$tmp/firmantes" -I "$FIRMA" -n "$FIRMA" -s "$1.sig" < "$1" >/dev/null 2>&1; }

git fetch -q origin main
git fetch -q origin "refs/tags/$V" 2>/dev/null || no "el tag $V no esta en origin"
commit=$(git rev-parse 'FETCH_HEAD^{commit}')
if propio=$(git rev-parse -q --verify "refs/tags/$V^{commit}"); then
  [ "$propio" = "$commit" ] || no "el tag $V de origin ($commit) no es el tuyo ($propio): alguien lo movio"
fi
git merge-base --is-ancestor "$commit" origin/main || no "el tag $V no esta en main"
pruebas=$(gh run list -R "$REPO" --workflow release --commit "$commit" --json conclusion --jq '.[0].conclusion')
[ "$pruebas" = success ] || no "los tests de $V no estan en verde (${pruebas:-sin correr})"

# La base sale de lo ultimo que se firmo con esta llave, no del tag anterior.
if [ -z "$DESDE" ]; then
  mkdir "$tmp/antes"
  gh release download -R "$REPO" -p manifest.json -p manifest.json.sig -D "$tmp/antes" >/dev/null 2>&1 || true
  if [ -f "$tmp/antes/manifest.json.sig" ] && firmado "$tmp/antes/manifest.json"; then
    DESDE=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["commit"])' "$tmp/antes/manifest.json")
  else
    no "la ultima version publicada no esta firmada con tu llave. Si ya firmaste alguna, es una senal de alarma: no sigas. Si es la primera, pasa el commit desde el que revisar: $0 $V <commit>"
  fi
fi
base=$(git rev-parse -q --verify "$DESDE^{commit}") || no "no encuentro el commit $DESDE"
[ "$base" != "$commit" ] || no "no hay nada nuevo desde $base"
git merge-base --is-ancestor "$base" "$commit" || no "$base no es anterior a $V"

# Un filtro cambia los archivos al sacarlos: se firmaria algo distinto de lo que se mostro.
if git grep -qE 'filter|working-tree-encoding|ident' "$commit" -- ':(icase,glob)**/.gitattributes'; then
  no "el .gitattributes de $V usa filtros: no se puede firmar"
fi

echo "Entra en $V (commit $commit), desde $(git describe --tags --always "$base") ($base):"
git --no-pager log --format='  %h %an: %s' "$base..$commit" | limpio
echo "Archivos que cambian:"
git --no-pager -c core.quotePath=true diff --text --no-textconv --no-ext-diff --stat=120 "$base" "$commit" | limpio
echo "Para ver el detalle: git diff --text --no-textconv --no-ext-diff $base $commit"
echo "Los nodos con actualizacion automatica la instalan solos, como root."
printf 'Para firmarla y publicarla escribi %s: ' "$V"
read -r ok || true
[ "$ok" = "$V" ] || no "cancelado, no se publico nada"

git worktree add -q --detach "$tmp/fuente" "$commit"      # lo que se mostro, no lo que haya a medio editar
(cd "$tmp/fuente" && bash ops/armar-release.sh "$V")
cd "$tmp/fuente/dist"
ssh-keygen -Y sign -f "$LLAVE" -n "$FIRMA" manifest.json
firmado manifest.json || no "la firma no verifica con $LLAVE.pub: no se publico nada"
gh release create "$V" ./*.tar.gz manifest.json manifest.json.sig -R "$REPO" --verify-tag --generate-notes
