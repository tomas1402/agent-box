import argparse
import os
import subprocess
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

from _comun import cargar_boxctl

bx = cargar_boxctl()
disco = bx.disco
DIA = 86400


class Adelgazar(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.raiz = Path(os.path.realpath(self.tmp.name))
        self.a = self.repo("a")

    def repo(self, nombre):
        """Un clon en clones/ con el trabajo en un worktree al lado, como en un nodo."""
        clon = self.raiz / "clones" / nombre
        clon.mkdir(parents=True)
        self.git(clon, "init", "-q", "-b", "main")
        self.git(clon, "-c", "user.email=t@x", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "raiz")
        d = self.raiz / nombre
        self.git(clon, "worktree", "add", "-q", "-b", "x", str(d))
        for x in ("node_modules/x", "front/node_modules/y", "api/bin", "herramientas/bin", "dist", ".caja/evidencia"):
            (d / x).mkdir(parents=True)
            (d / x / "f.txt").write_text("x" * 2000)
        (d / "api/api.csproj").write_text("<Project/>")
        (d / ".env").write_text("CLAVE=1\n")
        (d / "codigo.ts").write_text("1\n")
        (d / ".gitignore").write_text("node_modules\nbin\ndist\n.env\n.caja\n")
        self.git(d, "add", ".")
        self.git(d, "add", "-f", "dist/f.txt")  # un dist/ versionado no es regenerable
        self.git(d, "-c", "user.email=t@x", "-c", "user.name=t", "commit", "-qm", "base")
        (d / "codigo.ts").write_text("2 sin commitear\n")
        return d

    @staticmethod
    def git(d, *a):
        subprocess.run(["git", "-C", str(d), *a], check=True, capture_output=True)

    def correr(self, aplicar=True, dias=3, en_dias=10, uso=()):
        return disco.adelgazar([str(self.raiz)], dias, aplicar, lambda: None if uso is None else list(uso),
                               ahora=time.time() + en_dias * DIA)

    def test_borra_lo_regenerable_y_nada_mas(self):
        r = self.correr()
        self.assertEqual(r["fallos"], [])
        for x in ("node_modules", "front/node_modules", "api/bin"):
            self.assertFalse((self.a / x).exists(), x)
        for x in ("dist/f.txt", "herramientas/bin/f.txt", ".env", ".caja/evidencia/f.txt"):
            self.assertTrue((self.a / x).exists(), x)
        self.assertEqual((self.a / "codigo.ts").read_text(), "2 sin commitear\n")
        self.assertTrue((self.a / ".caja/adelgazado").exists())

    def test_ensayo_no_borra(self):
        r = self.correr(aplicar=False)
        self.assertEqual(r["worktrees"][0]["dirs"], 3)
        self.assertTrue((self.a / "node_modules").exists())
        self.assertFalse((self.a / ".caja/adelgazado").exists())

    def test_reciente_o_en_uso_no_se_toca(self):
        self.assertEqual(self.correr(en_dias=1)["recientes"], 1)
        self.assertEqual(self.correr(uso=[str(self.a / "front")])["ocupados"], [str(self.a)])
        self.assertTrue((self.a / "node_modules").exists())

    def test_sesion_en_el_hilo_protege_los_repos_que_contiene(self):
        (self.a / "front/node_modules").rename(self.a / "front/nm")
        dentro = self.a / "repo"
        self.git(self.raiz / "clones/a", "worktree", "add", "-q", "-b", "y", str(dentro))
        (dentro / ".gitignore").write_text("node_modules\n")
        (dentro / "node_modules").mkdir()
        self.assertEqual(sorted(self.correr(uso=[str(self.a)])["ocupados"]), [str(self.a), str(dentro)])

    def test_el_clon_principal_no_se_toca(self):
        clon = self.raiz / "clones/a"
        (clon / ".gitignore").write_text("node_modules\n")
        (clon / "node_modules").mkdir()
        self.correr()
        self.assertTrue((clon / "node_modules").exists())

    def test_el_clon_propio_de_una_caja_si(self):
        caja = self.raiz / "wt/123"
        caja.parent.mkdir()
        self.git(self.raiz, "clone", "-q", str(self.raiz / "clones/a"), str(caja))
        (caja / ".gitignore").write_text("node_modules\n")
        (caja / "node_modules").mkdir()
        self.correr()
        self.assertTrue((caja / "node_modules").exists(), "sin decir donde viven las cajas, un clon no se toca")
        disco.adelgazar([str(self.raiz)], 3, True, lambda: [], ahora=time.time() + 10 * DIA,
                        de_cajas=str(self.raiz / "wt"))
        self.assertFalse((caja / "node_modules").exists())
        self.assertTrue((caja / ".gitignore").exists())

    def test_en_un_nodo_git_corre_en_la_caja_y_borrar_en_el_host(self):
        with mock.patch.object(bx, "leer_env", return_value={"WORKSPACE": "/ws"}), \
                mock.patch.object(bx, "bitacora"), mock.patch.object(disco, "adelgazar") as ad:
            ad.return_value = {"mb": 0, "worktrees": [], "fallos": []}
            bx.op_adelgazar(argparse.Namespace(raiz=None, dias=3, aplicar=True))
        self.assertEqual(ad.call_args.kwargs["git"][:3], ["docker", "exec", "-i"])
        self.assertEqual(ad.call_args.kwargs["de_cajas"], "/ws/wt")
        self.assertEqual(ad.call_args.args[4], ["sudo", "-u", "agent"])

    def test_si_no_se_sabe_que_esta_en_uso_no_borra(self):
        r = self.correr(uso=None)
        self.assertFalse(r["aplicado"])
        self.assertTrue(r["fallos"])
        self.assertTrue((self.a / "node_modules").exists())

    def test_un_archivo_recien_tocado_cuenta_como_actividad(self):
        viejo = time.time() - 30 * DIA
        for d, ds, fs in os.walk(self.raiz, topdown=False):
            for x in fs + ds:
                os.utime(os.path.join(d, x), (viejo, viejo), follow_symlinks=False)
        os.utime(self.a, (viejo, viejo))
        self.assertEqual(len(self.correr(aplicar=False, en_dias=0)["worktrees"]), 1)
        os.utime(self.a / "codigo.ts")
        self.assertEqual(self.correr(aplicar=False, en_dias=0)["recientes"], 1)

    def test_dependencias_prestadas_por_symlink_se_respetan(self):
        b = self.raiz / "b"
        b.mkdir()
        (b / "node_modules").symlink_to(self.a / "node_modules")
        self.correr()
        self.assertTrue((self.a / "node_modules/x/f.txt").exists())
        self.assertFalse((self.a / "front/node_modules").exists())

    def test_cache_de_go_en_solo_lectura(self):
        ro = self.a / ".caja/gomod/pkg@v1"
        ro.mkdir(parents=True)
        (ro / "x.go").write_text("x")
        ro.chmod(0o555)
        r = self.correr()
        self.assertEqual(r["fallos"], [])
        self.assertFalse((self.a / ".caja/gomod").exists())


class LimpiarSigue(unittest.TestCase):
    def test_uno_que_falla_no_frena_al_resto(self):
        its = [{"path": p, "balde": "seguro", "orca": False} for p in ("/ws/malo", "/ws/bueno")]

        def podar(_cfg, p):
            if p == "/ws/malo":
                raise bx.BoxError("error_interno", "Permission denied")
            return {"path": p}

        with mock.patch.object(bx, "leer_env", return_value={"WORKSPACE": "/ws"}), \
                mock.patch.object(bx, "caja_corriendo", return_value=True), \
                mock.patch.object(bx, "listar_worktrees", return_value=["/ws/malo", "/ws/bueno"]), \
                mock.patch.object(bx, "clasificar", side_effect=its), \
                mock.patch.object(bx, "podar_uno", side_effect=podar), mock.patch.object(bx, "bitacora"):
            r = bx.op_limpiar(argparse.Namespace(aplicar=True))
        self.assertEqual(r["podados"], ["/ws/bueno"])
        self.assertEqual(r["fallos"], [{"path": "/ws/malo", "motivo": "Permission denied"}])

    def test_con_el_disco_apretado_alcanza_un_dia(self):
        self.assertEqual(bx.dias_para_adelgazar({"GC_CACHE_DIAS": "3"}, 60), 3)
        self.assertEqual(bx.dias_para_adelgazar({"GC_CACHE_DIAS": "3"}, 80), 1)
        self.assertEqual(bx.dias_para_adelgazar({"GC_CACHE_DIAS": "3", "GC_DISCO_PCT": "95"}, 90), 3)


if __name__ == "__main__":
    unittest.main()
