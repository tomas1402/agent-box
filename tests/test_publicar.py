"""ops/publicar.sh: firma lo que hay en el tag, y solo si esta en main, con tests en verde y confirmado."""
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

from _comun import RAIZ

ARMAR = """set -e
mkdir -p dist
cp fuente.txt dist/agent-box-linux-amd64.tar.gz
printf '{"version": "%s", "commit": "%s"}' "$1" "$(git rev-parse HEAD)" > dist/manifest.json
"""
GH = """#!/bin/sh
case "$1 $2" in
  "run list") echo "$PRUEBAS" ;;
  "release download") [ -d "$ANTES" ] || exit 1; while [ "$1" != -D ]; do shift; done; cp "$ANTES"/* "$2/" ;;
  "release create") shift 2; echo "$*" > "$SALIDA/args"; for f in "$@"; do [ -f "$f" ] && cp "$f" "$SALIDA/"; done; true ;;
  *) exit 9 ;;
esac
"""


class Publicar(unittest.TestCase):
    def setUp(self):
        t = tempfile.TemporaryDirectory()
        self.addCleanup(t.cleanup)
        d = self.d = Path(t.name).resolve()
        self.repo, self.salida = d / "repo", d / "salida"
        for p in (self.repo / "ops", self.salida, d / "bin"):
            p.mkdir(parents=True)
        self.env = {**{k: v for k, v in os.environ.items() if not k.startswith("GIT_")},
                    "PATH": f"{d / 'bin'}:{os.environ['PATH']}", "HOME": str(d), "GIT_CONFIG_NOSYSTEM": "1",
                    "LLAVE_RELEASE": str(d / "llave"), "SALIDA": str(self.salida), "PRUEBAS": "success", "ANTES": ""}
        (d / "bin" / "gh").write_text(GH)
        (d / "bin" / "gh").chmod(0o755)
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(d / "llave")], check=True)
        (self.repo / "ops" / "publicar.sh").write_text((RAIZ / "ops" / "publicar.sh").read_text())
        (self.repo / "ops" / "armar-release.sh").write_text(ARMAR)
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "Prueba")
        self.git("config", "user.email", "prueba@example.com")
        self.commit("uno")
        subprocess.run(["git", "init", "-q", "--bare", str(d / "origen.git")], check=True, env=self.env)
        self.git("remote", "add", "origin", "https://github.com/alguien/algo.git")
        self.git("config", f"url.{d / 'origen.git'}.insteadOf", "https://github.com/alguien/algo.git")
        self.git("tag", "v0.1.0")
        self.commit("dos")
        self.git("tag", "-a", "v0.2.0", "-m", "v0.2.0")
        self.git("push", "-q", "origin", "main", "--tags")

    def git(self, *a):
        return subprocess.run(["git", "-C", str(self.repo), *a], check=True, env=self.env, capture_output=True,
                              text=True).stdout.strip()

    def commit(self, texto):
        (self.repo / "fuente.txt").write_text(texto)
        self.git("add", "-A")
        self.git("commit", "-q", "-m", f"cambio {texto}")

    def correr(self, version="v0.2.0", confirma=None, desde="v0.1.0", **env):
        args = [version, desde] if desde else [version]
        return subprocess.run(["bash", str(self.repo / "ops" / "publicar.sh"), *args], capture_output=True, text=True,
                              input=(version if confirma is None else confirma) + "\n", env={**self.env, **env})

    def no_publica(self, motivo, *a, **k):
        r = self.correr(*a, **k)
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn(motivo, r.stderr)
        self.assertEqual(list(self.salida.iterdir()), [])

    def test_firma_y_publica_lo_del_tag(self):
        (self.repo / "fuente.txt").write_text("a medio editar")
        self.commit("posterior al tag")
        r = self.correr()
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual((self.salida / "agent-box-linux-amd64.tar.gz").read_text(), "dos")
        self.assertIn("cambio dos", r.stdout)
        self.assertNotIn("cambio uno", r.stdout)
        self.assertIn("v0.2.0", (self.salida / "args").read_text())
        self.assertIn("-R alguien/algo", (self.salida / "args").read_text())
        firmantes = self.d / "firmantes"
        firmantes.write_text("agent-box-release " + (self.d / "llave.pub").read_text())
        v = subprocess.run(["ssh-keygen", "-Y", "verify", "-f", str(firmantes), "-I", "agent-box-release", "-n",
                            "agent-box-release", "-s", str(self.salida / "manifest.json.sig")],
                           input=(self.salida / "manifest.json").read_bytes(), capture_output=True)
        self.assertEqual(v.returncode, 0, v.stderr)
        self.assertEqual(len(self.git("worktree", "list").splitlines()), 1)

    def anterior(self, commit, llave="llave"):
        """La ultima version publicada, firmada con esa llave."""
        d = self.d / "antes"
        d.mkdir()
        (d / "manifest.json").write_text('{"version": "v0.1.0", "commit": "%s"}' % commit)
        subprocess.run(["ssh-keygen", "-Y", "sign", "-f", str(self.d / llave), "-n", "agent-box-release",
                        str(d / "manifest.json")], check=True, capture_output=True)
        return str(d)

    def test_la_base_sale_de_lo_firmado_aunque_muevan_el_tag_anterior(self):
        antes = self.anterior(self.git("rev-parse", "v0.1.0"))
        self.git("push", "-q", "-f", "origin", "v0.2.0^{commit}:refs/tags/v0.1.0")
        r = self.correr(desde=None, ANTES=antes)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn("cambio dos", r.stdout)

    def test_la_version_anterior_no_es_tuya(self):
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(self.d / "ajena")], check=True)
        antes = self.anterior(self.git("rev-parse", "v0.1.0"), "ajena")
        self.no_publica("no esta firmada con tu llave", desde=None, ANTES=antes)

    def test_sin_version_anterior_pide_la_base(self):
        self.no_publica("no esta firmada con tu llave", desde=None)

    def test_tag_movido_en_origin(self):
        self.commit("ajeno")
        self.git("push", "-q", "origin", "main")
        self.git("push", "-q", "-f", "origin", "main:refs/tags/v0.2.0")
        self.no_publica("alguien lo movio")

    def test_un_merge_con_contenido_propio_se_ve(self):
        (self.repo / "puerta.txt").write_text("x")
        self.git("add", "-A")
        arbol = self.git("write-tree")
        c = self.git("commit-tree", arbol, "-p", "HEAD", "-p", "HEAD~1", "-m", "merge raro")
        self.git("reset", "-q", "--hard", c)
        self.git("tag", "v0.3.0")
        self.git("push", "-q", "origin", "main", "v0.3.0")
        r = self.correr("v0.3.0", confirma="no", desde="v0.2.0")
        self.assertIn("merge raro", r.stdout)
        self.assertIn("puerta.txt", r.stdout)

    def test_un_commit_no_puede_tapar_su_linea(self):
        (self.repo / "fuente.txt").write_text("tres")
        self.git("commit", "-qam", "malo\x1b[2K\x1b[1A\rinocente")
        self.git("tag", "v0.3.0")
        self.git("push", "-q", "origin", "main", "v0.3.0")
        r = subprocess.run(["bash", str(self.repo / "ops" / "publicar.sh"), "v0.3.0", "v0.2.0"], capture_output=True,
                           input=b"no\n", env=self.env)
        self.assertIn(b"inocente", r.stdout)
        self.assertNotIn(b"\x1b", r.stdout)
        self.assertNotIn(b"\r", r.stdout)

    def test_no_publica_si_la_firma_no_verifica(self):
        subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", str(self.d / "ajena")], check=True)
        falso = self.d / "bin" / "ssh-keygen"
        falso.write_text(f"""#!/bin/sh
if [ "$2" = sign ]; then exec {shutil.which("ssh-keygen")} -Y sign -f {self.d / "ajena"} -n agent-box-release manifest.json; fi
exec {shutil.which("ssh-keygen")} "$@"
""")
        falso.chmod(0o755)
        self.no_publica("la firma no verifica")

    def test_base_que_no_sirve(self):
        self.no_publica("no hay nada nuevo", desde="v0.2.0")
        self.git("checkout", "-q", "-b", "otra", "v0.1.0")
        self.commit("de costado")
        self.no_publica("no es anterior", desde="HEAD")

    def test_filtros_de_git(self):
        (self.repo / "sub").mkdir()
        (self.repo / "sub" / ".gitattributes").write_text("fuente.txt filter=lfs\n")
        self.commit("con filtro")
        self.git("tag", "v0.3.0")
        self.git("push", "-q", "origin", "main", "v0.3.0")
        self.no_publica("usa filtros", "v0.3.0")

    def test_sin_confirmar(self):
        self.no_publica("cancelado", confirma="si")

    def test_tests_sin_verde(self):
        for estado in ("failure", ""):
            with self.subTest(estado):
                self.no_publica("no estan en verde", PRUEBAS=estado)

    def test_tag_fuera_de_main(self):
        self.git("checkout", "-q", "-b", "otra")
        self.commit("tres")
        self.git("tag", "v0.3.0")
        self.git("push", "-q", "origin", "v0.3.0")
        self.no_publica("no esta en main", "v0.3.0")

    def test_tag_que_no_esta_en_origin(self):
        self.git("tag", "v0.4.0")
        self.no_publica("no esta en origin", "v0.4.0")

    def test_sin_llave(self):
        self.no_publica("falta la llave", LLAVE_RELEASE=str(self.d / "no-hay"))


if __name__ == "__main__":
    unittest.main()
