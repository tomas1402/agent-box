"""agent-box-actualizar: instala solo lo que prueba bien, y si falla deja lo anterior."""
import hashlib
import importlib.machinery
import importlib.util
import io
import json
import subprocess
import tarfile
import tempfile
import unittest
import urllib.error
from pathlib import Path

from _comun import RAIZ


def cargar():
    loader = importlib.machinery.SourceFileLoader("actualizar_mod", str(RAIZ / "host" / "agent-box-actualizar"))
    mod = importlib.util.module_from_spec(importlib.util.spec_from_loader("actualizar_mod", loader))
    loader.exec_module(mod)
    return mod


def boxd(version, cajas=("1", "2"), lista_en=None):
    """Un boxd de mentira: solo conoce `version` y `--state-dir X list`. Con lista_en, `list` solo anda corrido
    desde ese directorio."""
    lista = json.dumps({"ok": True, "datos": {"cajas": [{"wi": c} for c in cajas]}})
    ver = json.dumps({"ok": True, "datos": {"version": version}})
    freno = f'case "$0" in {lista_en}/*) ;; *) echo rota >&2; exit 1 ;; esac' if lista_en else ":"
    return (f"#!/bin/sh\ncase \"$*\" in *version*) echo '{ver}' ;; '--json --state-dir '*' list') {freno}\n echo '{lista}' ;; "
            "*) echo unknown >&2; exit 2 ;; esac\n")


def paquete(archivos):
    b = io.BytesIO()
    with tarfile.open(fileobj=b, mode="w:gz") as t:
        for n, s in archivos.items():
            i = tarfile.TarInfo(n)
            i.size = len(s.encode())
            t.addfile(i, io.BytesIO(s.encode()))
    return b.getvalue()


def crear_llave(ruta):
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "prueba", "-f", str(ruta)], check=True)
    return ruta


class Actualizar(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        t = tempfile.TemporaryDirectory()
        cls.addClassCleanup(t.cleanup)
        cls.llave, cls.ajena = (crear_llave(Path(t.name) / n) for n in ("buena", "ajena"))

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        d = Path(self.tmp.name).resolve()
        self.m = m = cargar()
        m.BIN, m.DATOS, m.LOG = d / "bin", d / "datos", d / "log"
        m.CONF, m.BOXD_CONF = d / "actualizar.conf", d / "boxd.conf"
        m.FIRMANTES = d / "firmantes"
        m.FIRMANTES.write_text('agent-box-release namespaces="agent-box-release" '
                               + self.llave.with_suffix(".pub").read_text())
        self.firmar_con, self.namespace, self.firma = self.llave, "agent-box-release", None
        m.BIN.mkdir()
        (d / "wi").mkdir()
        (d / "wi" / "1.json").write_text("{}")
        m.CONF.write_text("# nota\nrepo=alguien/algo\n")
        m.BOXD_CONF.write_text(f"state-dir={d / 'wi'}\n")
        self.poner("boxd", boxd("v0.1.0"))
        self.poner("boxctl", "viejo")
        self.pedidos = []
        self.publicar("v0.2.0")
        m.bajar = self.bajar

    def poner(self, n, s):
        (self.m.BIN / n).write_text(s)
        (self.m.BIN / n).chmod(0o755)

    def leer(self, n):
        return (self.m.BIN / n).read_text()

    def bajar(self, url):
        self.pedidos.append(url)
        manifest = json.dumps(self.manifest).encode()
        if url.endswith("manifest.json"):
            return manifest
        if url.endswith("manifest.json.sig"):
            return self.firma if self.firma is not None else self.firmar(manifest)
        return self.datos

    def firmar(self, datos):
        return subprocess.run(["ssh-keygen", "-Y", "sign", "-f", str(self.firmar_con), "-n", self.namespace],
                              input=datos, capture_output=True, check=True).stdout

    def rechaza(self, motivo):
        with self.assertRaisesRegex(self.m.Falla, motivo):
            self.m.actualizar(True)
        self.quedo_lo_viejo()
        self.assertFalse([u for u in self.pedidos if u.endswith(".tar.gz")])
        self.assertEqual(self.m.memoria().get("descartadas", []), [])

    def publicar(self, version, **cambios):
        archivos = {"boxd": boxd(version), "boxctl": "nuevo = 1\n", "agent-box-actualizar": "nada = 1\n",
                    "extra.py": "x = 1\n", **cambios}
        self.datos = paquete({k: v for k, v in archivos.items() if v is not None})
        p = {"archivo": "a.tar.gz", "sha256": hashlib.sha256(self.datos).hexdigest()}
        self.manifest = {"version": version, "paquetes": {"amd64": p, "arm64": p}}

    def quedo_lo_viejo(self):
        self.assertEqual(self.leer("boxctl"), "viejo")
        self.assertEqual(self.m.version_de(self.m.BIN / "boxd"), "v0.1.0")
        self.assertFalse((self.m.BIN / "extra.py").exists())
        self.assertEqual([p.name for p in self.m.BIN.iterdir() if p.name.endswith(".nuevo")], [])

    def test_instala_y_despues_esta_al_dia(self):
        self.assertEqual(self.m.actualizar(True)["resultado"], "actualizado")
        self.assertEqual(self.leer("boxctl"), "nuevo = 1\n")
        self.assertEqual(self.m.version_de(self.m.BIN / "boxd"), "v0.2.0")
        self.assertEqual(self.m.actualizar(True)["resultado"], "al_dia")
        self.assertIn('"a": "v0.2.0"', self.m.LOG.read_text())

    def test_un_gate_en_curso_sigue_con_su_binario(self):
        with (self.m.BIN / "boxd").open() as abierto:
            self.m.actualizar(True)
            self.assertIn("v0.1.0", abierto.read())

    def test_sin_aplicar_no_toca_nada(self):
        self.assertEqual(self.m.actualizar(False)["resultado"], "hay_version_nueva")
        self.quedo_lo_viejo()
        self.assertFalse([u for u in self.pedidos if u.endswith(".tar.gz")])

    def test_firma_de_otra_llave(self):
        self.firmar_con = self.ajena
        self.rechaza("is not signed")

    def test_firma_hecha_para_otra_cosa(self):
        self.namespace = "git"
        self.rechaza("is not signed")

    def test_manifest_cambiado_despues_de_firmar(self):
        self.firma = self.firmar(json.dumps(self.manifest).encode())
        self.publicar("v0.9.0")
        self.rechaza("is not signed")

    def test_firma_vacia_o_basura(self):
        for self.firma in (b"", b"cualquier cosa"):
            with self.subTest(self.firma):
                self.rechaza("is not signed")

    def test_no_lee_el_manifest_antes_de_verificarlo(self):
        self.m.bajar = lambda url: b"no es json"
        self.rechaza("is not signed")

    def test_volver_no_repone_un_actualizador_que_no_mira_firmas(self):
        for viejo, queda in (("sin firmas = 1\n", "nada = 1\n"), ("def verificar_firma(): pass\n",) * 2):
            with self.subTest(viejo):
                self.poner("boxd", boxd("v0.1.0"))
                self.poner("agent-box-actualizar", viejo)
                self.m.recordar(descartadas=[])
                self.m.actualizar(True)
                self.m.volver()
                self.assertEqual(self.m.version_de(self.m.BIN / "boxd"), "v0.1.0")
                self.assertEqual(self.leer("agent-box-actualizar"), queda)

    def test_version_sin_firma(self):
        def sin_firma(url, bajar=self.bajar):
            if url.endswith(".sig"):
                raise urllib.error.HTTPError(url, 404, "no", {}, None)
            return bajar(url)
        self.m.bajar = sin_firma
        self.rechaza("has no signature")

    def test_nodo_sin_firmantes_no_instala(self):
        self.m.FIRMANTES.unlink()
        self.rechaza("missing .*firmantes")

    def test_nunca_baja_de_version(self):
        self.publicar("v0.0.9")
        self.assertEqual(self.m.actualizar(True)["resultado"], "al_dia")
        self.quedo_lo_viejo()

    def test_un_build_suelto_se_reemplaza(self):
        self.poner("boxd", boxd("97e3859"))
        self.assertEqual(self.m.actualizar(True)["resultado"], "actualizado")

    def test_sha_distinto_no_instala_y_se_reintenta(self):
        self.datos += b"x"
        with self.assertRaisesRegex(self.m.Falla, "sha256"):
            self.m.actualizar(True)
        self.quedo_lo_viejo()
        self.assertEqual(self.m.memoria().get("descartadas", []), [])

    def test_version_que_pierde_cajas_no_se_instala_ni_se_reintenta(self):
        self.publicar("v0.2.0", boxd=boxd("v0.2.0", cajas=("1",)))
        with self.assertRaisesRegex(self.m.Falla, "does not see the same boxes"):
            self.m.actualizar(True)
        self.quedo_lo_viejo()
        self.assertEqual(self.m.actualizar(True)["resultado"], "descartada")
        self.publicar("v0.2.1")
        self.assertEqual(self.m.actualizar(True)["resultado"], "actualizado")

    def test_boxctl_roto_no_se_instala(self):
        self.publicar("v0.2.0", boxctl="import no_existe_este_modulo\n")
        with self.assertRaises(self.m.Falla):
            self.m.actualizar(True)
        self.quedo_lo_viejo()

    def test_boxctl_que_deja_de_andar_no_se_instala(self):
        self.poner("boxctl", "print('{\"ok\": true}')\n")
        viejo = self.leer("boxctl")
        self.publicar("v0.2.0", boxctl="import sys\nprint('{\"ok\": %s}' % str('version' in sys.argv).lower())\n")
        with self.assertRaisesRegex(self.m.Falla, "boxctl status fails"):
            self.m.actualizar(True)
        self.assertEqual(self.leer("boxctl"), viejo)

    def test_si_falla_ya_instalada_repone(self):
        self.publicar("v0.2.0", boxd=boxd("v0.2.0", lista_en=str(self.m.DATOS)))
        with self.assertRaisesRegex(self.m.Falla, "v0.1.0 was restored"):
            self.m.actualizar(True)
        self.quedo_lo_viejo()

    def test_paquete_con_rutas_o_enlaces(self):
        for nombre in ("../boxd", "/etc/passwd", "sub/boxd", "sudo"):
            with self.subTest(nombre), tempfile.TemporaryDirectory() as d:
                with self.assertRaisesRegex(self.m.Falla, "unexpected"):
                    self.m.desempacar(paquete({nombre: "x"}), Path(d))
        b = io.BytesIO()
        with tarfile.open(fileobj=b, mode="w:gz") as t:
            i = tarfile.TarInfo("boxd")
            i.type, i.linkname = tarfile.SYMTYPE, "/etc/passwd"
            t.addfile(i)
        with tempfile.TemporaryDirectory() as d, self.assertRaisesRegex(self.m.Falla, "unexpected"):
            self.m.desempacar(b.getvalue(), Path(d))

    def test_volver_repone_y_no_la_vuelve_a_tomar(self):
        self.m.actualizar(True)
        self.assertEqual(self.m.volver()["instalada"], "v0.1.0")
        self.quedo_lo_viejo()
        self.assertEqual(self.m.actualizar(True)["resultado"], "descartada")
        with self.assertRaisesRegex(self.m.Falla, "there is no previous version"):
            self.m.volver()

    def test_repo_sin_versiones_no_es_un_error(self):
        def nada(url):
            raise urllib.error.HTTPError(url, 404, "no", {}, None)
        self.m.bajar = nada
        self.assertEqual(self.m.actualizar(True)["resultado"], "sin_versiones_publicadas")
        self.quedo_lo_viejo()

    def test_solo_https(self):
        m = cargar()
        with self.assertRaisesRegex(m.Falla, "https"):
            m.bajar("http://ejemplo.test/x")

    def test_la_prueba_usa_status_y_no_estado(self):
        self.poner("boxctl", "import sys\nprint('{\"ok\": %s}' % str(sys.argv[1:] == ['--json', 'status']).lower())\n")
        self.assertTrue(self.m.boxctl_anda(self.m.BIN / "boxctl"))

    def test_boxd_es_lo_ultimo_que_cambia(self):
        self.assertEqual(self.m.orden(["boxd", "disco.py", "boxctl"])[-1], "boxd")


if __name__ == "__main__":
    unittest.main()
