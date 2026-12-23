# shellcheck shell=sh
# Pasa un `git worktree` a clon propio, en el lugar. Lo corre boxd (ver clonpropio.go).
# Argumentos: worktree, rama destino (puede ser vacia), URL del remoto (puede ser vacia).
set -eu
wt=$1 destino=$2 remoto=$3
no() { echo "$1" >&2; exit 1; }
cd "$wt" || no "cannot enter the worktree"
[ -f .git ] && [ ! -h .git ] || no "its .git is not the one of a git worktree"
export GIT_TERMINAL_PROMPT=0 GIT_OPTIONAL_LOCKS=0
# El clon principal puede ser de otro usuario; quien corre esto nunca es root.
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0='*'
viejo=$(git rev-parse --path-format=absolute --git-dir)
comun=$(git rev-parse --path-format=absolute --git-common-dir)
case "$viejo" in
  "$comun"/worktrees/*/*) no "its .git is not the one of a git worktree" ;;
  "$comun"/worktrees/?*) ;;
  *) no "its .git is not the one of a git worktree" ;;
esac
for x in MERGE_HEAD CHERRY_PICK_HEAD REVERT_HEAD rebase-merge rebase-apply BISECT_LOG; do
  [ ! -e "$viejo/$x" ] || no "there is a half-done git operation ($x)"
done
[ ! -e "$viejo/config.worktree" ] || no "it has its own worktree configuration (sparse checkout)"
sha=$(git rev-parse --verify -q 'HEAD^{commit}') || no "it has no commits"
rama=$(git symbolic-ref --short -q HEAD || true)
estado() { git status --porcelain=v1 -- . ':(exclude,top).git.nuevo' ':(exclude,top).git.viejo'; }
antes=$(estado)

tmp=$wt/.git.nuevo
[ ! -e "$tmp" ] && [ ! -e "$wt/.git.viejo" ] || no ".git.nuevo or .git.viejo were left over from a previous attempt"
hecho=0
limpiar() {
  if [ "$hecho" = 0 ] && [ -f "$wt/.git.viejo" ]; then
    rm -rf "$wt/.git"
    mv "$wt/.git.viejo" "$wt/.git"
  fi
  rm -rf "$tmp"
}
trap limpiar EXIT
trap 'exit 1' HUP INT TERM

git init -q "$tmp"
nuevo=$tmp/.git
g() { git --git-dir="$nuevo" "$@"; }
g config core.bare false
if [ -f "$comun/shallow" ]; then cp "$comun/shallow" "$nuevo/shallow"; fi

# Del clon principal solo se lee. Lo que git tenga que escribir para esto (el arbol de lo que
# esta en stage) va directo al repo nuevo.
desde() { GIT_OBJECT_DIRECTORY="$nuevo/objects" GIT_ALTERNATE_OBJECT_DIRECTORIES="$comun/objects" git "$@"; }
cp "$viejo/index" "$nuevo/index"
arbol=$(GIT_INDEX_FILE="$nuevo/index" desde write-tree) || no "the index has unresolved conflicts"
base=
[ -z "$destino" ] || base=$(git rev-parse --verify -q "refs/remotes/origin/$destino^{commit}" || true)
{ printf '%s\n' "$sha" "$arbol"; [ -z "$base" ] || echo "$base"; } > "$tmp/quiero"
desde pack-objects -q --revs --delta-base-offset "$nuevo/objects/pack/pack" < "$tmp/quiero" >/dev/null
if [ -n "$rama" ]; then
  g update-ref "refs/heads/$rama" "$sha"
  g symbolic-ref HEAD "refs/heads/$rama"
else
  g update-ref --no-deref HEAD "$sha"
fi
[ -z "$base" ] || g update-ref "refs/remotes/origin/$destino" "$base"
if [ -n "$remoto" ]; then
  g config remote.origin.url "$remoto"
  g config remote.origin.fetch '+refs/heads/*:refs/remotes/origin/*'
fi
for k in user.name user.email; do
  v=$(git config "$k" || true)
  [ -z "$v" ] || g config "$k" "$v"
done
if [ -f "$comun/info/exclude" ]; then cp "$comun/info/exclude" "$nuevo/info/exclude"; fi

mv "$wt/.git" "$wt/.git.viejo"
mv "$nuevo" "$wt/.git"
[ "$(git rev-parse HEAD)" = "$sha" ] || no "HEAD was not left on the same commit"
[ "$(git write-tree)" = "$arbol" ] || no "the index was not left the same"
faltan=$(git rev-list --objects --quiet HEAD 2>&1) || no "the new clone is missing objects: $faltan"
[ "$(estado)" = "$antes" ] || no "git status does not give the same result as before"
hecho=1
rm -f "$wt/.git.viejo"
# El clon principal deja de tener la rama tomada por este directorio, si se puede escribir ahi.
rm -rf "$viejo" 2>/dev/null || true
