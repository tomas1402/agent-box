#!/usr/bin/env bash
# Arma en dist/ lo que baja agent-box-actualizar: un paquete por arquitectura y el manifest.
#   ops/armar-release.sh v1.2.3
set -euo pipefail
cd "$(dirname "$0")/.."
V=${1:-}
[[ "$V" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "usage: $0 vX.Y.Z" >&2; exit 2; }
mkdir -p dist
# Sin el usuario de quien arma el paquete.
if [[ "$(tar --version)" == *GNU* ]]; then duenio=(--owner=root:0 --group=root:0); else duenio=(--uid 0 --gid 0 --uname root --gname root); fi
paquetes=""
for arq in amd64 arm64; do
  tmp=$(mktemp -d)
  (cd boxd && GOOS=linux GOARCH=$arq CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$V" -o "$tmp/boxd" ./cmd/boxd)
  sed "s/^VERSION = .*/VERSION = \"${V#v}\"/" boxctl/boxctl > "$tmp/boxctl"
  cp boxctl/*.py host/agent-box-actualizar "$tmp/"
  chmod 755 "$tmp/boxctl"
  f="agent-box-linux-$arq.tar.gz"
  # Sin entrada para el directorio: el nodo solo acepta archivos.
  (cd "$tmp" && COPYFILE_DISABLE=1 tar --no-xattrs "${duenio[@]}" -czf - -- *) > "dist/$f"
  sha=$(python3 -c 'import hashlib,sys; print(hashlib.sha256(open(sys.argv[1],"rb").read()).hexdigest())' "dist/$f")
  paquetes="$paquetes${paquetes:+, }\"$arq\": {\"archivo\": \"$f\", \"sha256\": \"$sha\"}"
  rm -r "$tmp"
done
printf '{"version": "%s", "commit": "%s", "paquetes": {%s}}\n' "$V" "$(git rev-parse HEAD)" "$paquetes" > dist/manifest.json
cat dist/manifest.json
