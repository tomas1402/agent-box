import os
import argparse
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from _comun import cargar_boxctl

bx = cargar_boxctl()
LIM = {**bx.DEFAULTS, "GC_HUERFANO_MIN": "10", "SUITE_MAX_MIN": "45", "SUITE_MAX_GB": "6",
       "MEM_ALERTA_PCT": "80", "MEM_CORTE_PCT": "90"}
H = 3600


def P(pid, ppid, comm, args=None, edad=H, rss_mb=100, cwd=""):
    return {"pid": pid, "ppid": ppid, "comm": comm, "args": args or comm, "edadS": edad,
            "rssKb": rss_mb * 1024, "cwd": cwd}


BASE = [P(1, 0, "docker-init"), P(7, 1, "sleep", "sleep infinity"),
        P(50, 1, "MainThread", "/home/agent/.orca-remote/runtimes/node-x/bin/node orcad"),
        P(100, 50, "claude", "claude --plugin-dir x", cwd="/ws/a")]


def plan(procs, usada=4, limite=12):
    return bx.planear_gc_procesos(BASE + procs, LIM, usada, limite)


class AvisosDelVigia(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.archivo = Path(d.name, "run", "avisados.json")
        p = mock.patch.object(bx, "AVISADOS", self.archivo)
        p.start()
        self.addCleanup(p.stop)

    def pasadas(self, pcts):
        """Una pasada del vigia cada 30 s con esa memoria. Devuelve los porcentajes avisados."""
        avisos, cfg = [], {**LIM, "WORKSPACE": "/ws", "MEM_GB": "12"}
        a = argparse.Namespace(alcance="memoria", aplicar=False)
        with mock.patch.object(bx, "leer_env", return_value=cfg), \
                mock.patch.object(bx, "inspeccionar_caja", return_value={"x": 1}), \
                mock.patch.object(bx, "leer_procesos", return_value=BASE), \
                mock.patch.object(bx, "avisar", side_effect=lambda _c, al: avisos.append(al[0]["valor"])):
            for i, pct in enumerate(pcts):
                with mock.patch.object(bx, "mem_caja", return_value=(pct, 100)), \
                        mock.patch.object(bx.time, "time", return_value=1e9 + 30 * i):
                    bx.op_gc(a)
        return avisos

    def test_una_hora_en_alerta_son_dos_avisos_y_no_120(self):
        self.assertEqual(self.pasadas([85] * 120), [85, 85])

    def test_pasar_al_corte_avisa_en_el_momento(self):
        self.assertEqual(self.pasadas([85, 85, 92, 92]), [85, 92])

    def test_oscilar_alrededor_del_umbral_no_repite(self):
        self.assertEqual(self.pasadas([85, 70] * 10), [85])

    def test_sin_memoria_de_avisos_avisa_igual(self):
        self.archivo.parent.mkdir()
        for roto in ("{", "[]", '{"memoria-alerta": "x"}'):
            self.archivo.write_text(roto)
            self.assertTrue(bx.toca_avisar("memoria-alerta", {}))
        self.archivo.write_text('{"memoria-alerta": 9e12}')  # el reloj del nodo volvio atras
        self.assertTrue(bx.toca_avisar("memoria-alerta", {}))


class GcProcesos(unittest.TestCase):
    def tipos(self, r):
        return [(a["tipo"], a["pid"]) for a in r["acciones"]]

    def test_nunca_toca_protegidos_ni_lo_que_cuelga_de_un_claude(self):
        r = plan([P(101, 100, "node", "node jest", edad=10 * H, rss_mb=9000)], usada=11.5)
        pids = {p for a in r["acciones"] for p in a["pids"]}
        self.assertTrue(pids.isdisjoint({1, 7, 50, 100}))

    def test_huerfano_viejo_sin_agente_se_mata_con_su_subarbol(self):
        r = plan([P(200, 1, "node", "node jest", cwd="/ws/muerto"), P(201, 200, "node", "jest-worker")])
        self.assertEqual(self.tipos(r), [("huerfano", 200)])
        self.assertEqual(r["acciones"][0]["pids"], [200, 201])

    def test_huerfano_reciente_se_respeta(self):
        self.assertEqual(plan([P(200, 1, "node", edad=60)])["acciones"], [])

    def test_huerfano_en_el_worktree_de_un_claude_vivo_se_respeta(self):
        self.assertEqual(plan([P(200, 1, "node", "npm run dev", cwd="/ws/a/front")])["acciones"], [])

    def test_lanzado_por_docker_exec_no_es_huerfano(self):
        self.assertEqual(plan([P(300, 0, "bash", "bash -l")])["acciones"], [])

    def test_suite_que_pasa_el_tope_de_tiempo(self):
        r = plan([P(400, 0, "bash", "bash -lc x"), P(401, 400, "node", "node node_modules/.bin/jest", edad=50 * 60)])
        self.assertEqual(self.tipos(r), [("suite-tiempo", 401)])

    def test_suite_que_pasa_el_tope_de_ram_cuenta_sus_workers(self):
        r = plan([P(400, 0, "bash"), P(401, 400, "node", "npx jest", edad=60, rss_mb=500),
                  P(402, 401, "node", "jest-worker/processChild.js", rss_mb=3000),
                  P(403, 401, "node", "jest-worker/processChild.js", rss_mb=3000)])
        self.assertEqual(self.tipos(r), [("suite-ram", 401)])

    def test_memoria_al_corte_mata_la_suite_mas_grande_y_alerta(self):
        r = plan([P(400, 0, "bash"), P(401, 400, "node", "npx jest", edad=60, rss_mb=1000),
                  P(500, 0, "bash"), P(501, 500, "node", "npx vitest", edad=60, rss_mb=3000)], usada=11, limite=12)
        self.assertEqual(self.tipos(r), [("memoria-alta", 501)])
        self.assertTrue(r["alerta"])

    def test_debajo_del_corte_solo_alerta(self):
        r = plan([P(400, 0, "bash"), P(401, 400, "node", "npx jest", edad=60)], usada=10, limite=12)
        self.assertEqual((r["acciones"], r["alerta"]), ([], True))


CAJA_VIVA = {"State": {"Running": True}}


class Salvar(unittest.TestCase):
    def setUp(self):
        self.d = Path(tempfile.mkdtemp())
        g = lambda *a: subprocess.run(["git", "-C", str(self.d), *a], check=True, capture_output=True, text=True)
        self.g = g
        g("init", "-q", "-b", "feature/x"); g("config", "user.email", "t@x"); g("config", "user.name", "t")
        (self.d / "a.txt").write_text("uno\n"); g("add", "."); g("commit", "-qm", "base")
        (self.d / "a.txt").write_text("dos\n")            # modificado sin stage
        (self.d / "nuevo.txt").write_text("nuevo\n")      # no trackeado
        (self.d / "b.txt").write_text("staged\n"); g("add", "b.txt")

    def test_snapshot_no_toca_head_index_ni_archivos(self):
        antes = (self.g("rev-parse", "HEAD").stdout, self.g("status", "--porcelain").stdout)
        with mock.patch.object(bx, "EN_CAJA", []):
            s = bx.snapshot_wip(str(self.d), {"GIT_NAME": "Operador", "GIT_EMAIL": "t@x"}, "20261103-1200")
        self.assertEqual((self.g("rev-parse", "HEAD").stdout, self.g("status", "--porcelain").stdout), antes)
        self.assertEqual(s["ref"], "refs/wip/feature/x/20261103-1200")
        arbol = self.g("ls-tree", "-r", "--name-only", s["ref"]).stdout.split()
        self.assertEqual(sorted(arbol), ["a.txt", "b.txt", "nuevo.txt"])
        self.assertEqual(self.g("show", f"{s['ref']}:a.txt").stdout, "dos\n")
        self.assertEqual(self.g("rev-parse", f"{s['ref']}^").stdout, antes[0])
        self.assertNotIn("claude", self.g("log", "-1", "--format=%B", s["ref"]).stdout.lower())

    def test_config_del_agente_no_hace_correr_nada(self):
        marca = self.d.parent / (self.d.name + ".marca")
        script = self.d.parent / (self.d.name + ".sh")
        script.write_text(f"#!/bin/sh\ntouch {marca}\n"); script.chmod(0o755)
        hooks = Path(tempfile.mkdtemp())
        for h in ("post-index-change", "pre-commit", "reference-transaction"):
            (hooks / h).write_text(f"#!/bin/sh\ntouch {marca}\n"); (hooks / h).chmod(0o755)
        self.g("config", "core.fsmonitor", str(script)); self.g("config", "core.hooksPath", str(hooks))
        # Control: un git status común sí corre lo plantado. Si no, este test no prueba nada.
        subprocess.run(["git", "-C", str(self.d), "status", "--porcelain"], capture_output=True)
        if not marca.exists():
            self.skipTest("este git no corre el fsmonitor plantado")
        marca.unlink()
        with mock.patch.object(bx, "EN_CAJA", []):
            bx.clasificar(str(self.d))
            bx.snapshot_wip(str(self.d), {"GIT_NAME": "Operador", "GIT_EMAIL": "t@x"}, "20261214-1200")
        self.assertFalse(marca.exists(), "boxctl ejecutó un hook o el fsmonitor del repo del agente")

    def test_dry_run_no_escribe_refs(self):
        cfg = {"WORKSPACE": str(self.d.parent)}
        with mock.patch.object(bx, "EN_CAJA", []), mock.patch.object(bx, "leer_env", return_value=cfg), \
                mock.patch.object(bx, "inspeccionar_caja", return_value=CAJA_VIVA), \
                mock.patch.object(bx, "listar_worktrees", return_value=[str(self.d)]):
            r = bx.op_salvar(argparse.Namespace(aplicar=False))
        self.assertEqual(len(r["salvados"]), 1)
        self.assertEqual(self.g("for-each-ref", "refs/wip").stdout, "")

    def test_aplicar_deja_el_ref_local_aunque_el_push_falle(self):
        cfg = {"WORKSPACE": str(self.d.parent), "GIT_NAME": "T", "GIT_EMAIL": "t@x"}
        with mock.patch.object(bx, "EN_CAJA", []), mock.patch.object(bx, "leer_env", return_value=cfg), \
                mock.patch.object(bx, "inspeccionar_caja", return_value=CAJA_VIVA), \
                mock.patch.object(bx, "bitacora"), \
                mock.patch.object(bx, "listar_worktrees", return_value=[str(self.d)]):
            r = bx.op_salvar(argparse.Namespace(aplicar=True))
        self.assertFalse(r["salvados"][0]["pusheado"])  # el repo de prueba no tiene origin
        self.assertIn("refs/wip/feature/x/", self.g("for-each-ref", "refs/wip").stdout)

    def test_git_corre_adentro_de_la_caja_nunca_en_el_host(self):
        vistos = []
        def sh_falso(cmd, timeout=60, inp=None):
            vistos.append(cmd)
            return subprocess.CompletedProcess(cmd, 0, "", "")
        with mock.patch.object(bx, "sh", side_effect=sh_falso):
            bx.clasificar("/ws/wt/1")
            bx._git("/ws/wt/1", "status")
        gits = [c for c in vistos if "git" in c]
        self.assertTrue(gits)
        for c in gits:
            self.assertEqual(c[:5], ["docker", "exec", "-u", "agent", bx.BOX], c)

    def test_con_la_caja_apagada_no_hay_datos_y_no_corre_nada_del_repo(self):
        # Un filtro plantado en el clon: con la caja apagada boxctl no corre git en el host.
        marca = self.d.parent / (self.d.name + ".filtro")
        script = self.d.parent / (self.d.name + ".filtro.sh")
        script.write_text(f"#!/bin/sh\ntouch {marca}\ncat\n"); script.chmod(0o755)
        (self.d / ".gitattributes").write_text("* filter=trampa\n")
        self.g("config", "filter.trampa.clean", str(script)); self.g("config", "filter.trampa.smudge", str(script))
        (self.d / "a.txt").write_text("tres\n")
        subprocess.run(["git", "-C", str(self.d), "status", "--porcelain"], capture_output=True)
        if not marca.exists():
            self.skipTest("este git no corre el filtro plantado")
        marca.unlink()
        real = os.path.realpath(str(self.d))
        cfg = {"WORKSPACE": os.path.dirname(real), "GIT_NAME": "T", "GIT_EMAIL": "t@x"}
        with mock.patch.object(bx, "leer_env", return_value=cfg), mock.patch.object(bx, "bitacora"), \
                mock.patch.object(bx, "inspeccionar_caja", return_value={"State": {"Running": False}}), \
                mock.patch.object(bx, "listar_worktrees", return_value=[real]):
            salvar = bx.op_salvar(argparse.Namespace(aplicar=True))
            limpiar = bx.op_limpiar(argparse.Namespace(aplicar=True))
            with self.assertRaises(bx.BoxError) as e:
                bx.podar_uno(cfg, str(self.d))
        self.assertTrue(salvar["sinDatos"] and limpiar["sinDatos"])
        self.assertEqual((salvar["salvados"], limpiar["worktrees"], limpiar["podados"]), ([], [], []))
        self.assertEqual(e.exception.codigo, "dependencia_faltante")
        self.assertFalse(marca.exists(), "boxctl corrio git en el host sobre el repo del agente")
        self.assertEqual(self.g("for-each-ref", "refs/wip").stdout, "")


class CajaReiniciarSalva(unittest.TestCase):
    def test_salva_antes_de_borrar_y_frena_si_salvar_falla(self):
        orden = []
        with mock.patch.object(bx, "leer_env", return_value={}), \
                mock.patch.object(bx, "inspeccionar_caja", return_value={"x": 1}), \
                mock.patch.object(bx, "contar_agentes", return_value=0), \
                mock.patch.object(bx, "op_salvar", side_effect=lambda a: orden.append("salvar") or
                                  {"salvados": [], "fallos": [{"path": "/w", "mensaje": "x"}]}), \
                mock.patch.object(bx, "sh", side_effect=lambda c, **k: orden.append(c[1])):
            with self.assertRaises(bx.BoxError):
                bx.op_caja_reiniciar(argparse.Namespace(forzar=False))
        self.assertEqual(orden, ["salvar"])


if __name__ == "__main__":
    unittest.main()
