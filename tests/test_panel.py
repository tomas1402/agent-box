import json
import tempfile
import threading
import unittest
import urllib.request
from pathlib import Path
from unittest import mock

from _comun import cargar_boxctl

bx = cargar_boxctl()


WT = {
    "worktreeId": "repo::/tmp/frontends/us-1",
    "repo": "frontends",
    "path": "/tmp/frontends/us-1",
    "branch": "refs/heads/feature/us-1",
    "displayName": "us 1",
    "workspaceStatus": "in-progress",
    "hostId": "local",
    "isArchived": False,
    "isMainWorktree": False,
    "liveTerminalCount": 1,
    "lastActivityAt": 1794102069230,
    "linkedIssue": {"title": "US 123 (titulo de ejemplo)"},
    "unread": True,
}


class Proyeccion(unittest.TestCase):
    def test_lee_el_json_real_de_orca(self):
        fila = bx.proyectar_worktree(WT)
        self.assertEqual(fila["id"], "repo::/tmp/frontends/us-1")
        self.assertEqual(fila["repo"], "frontends")
        self.assertEqual(fila["rama"], "feature/us-1")
        self.assertEqual(fila["seguimiento"], "US 123 (titulo de ejemplo)")
        self.assertTrue(fila["actividad"].startswith("2026-"))

    def test_sin_terminal_no_cuenta_como_en_curso(self):
        quieto = bx.proyectar_worktree({**WT, "liveTerminalCount": 0, "repo": "repo-b"})
        vivo = bx.proyectar_worktree(WT)
        sesiones, abiertos = bx.partir_sesiones([quieto, vivo])
        self.assertEqual([f["repo"] for f in sesiones], ["frontends"])
        self.assertEqual([f["repo"] for f in abiertos], ["repo-b"])

    def test_el_clon_principal_quieto_no_entra(self):
        principal = {**WT, "isMainWorktree": True, "liveTerminalCount": 0, "repo": "yo"}
        activo = {**WT}
        self.assertEqual([f["repo"] for f in bx.en_curso([
            bx.proyectar_worktree(principal), bx.proyectar_worktree(activo),
        ])], ["frontends"])

    def test_reloj_lista_esperando_y_un_archivo_roto_no_tira_el_panel(self):
        with tempfile.TemporaryDirectory() as d:
            Path(d, "123.json").write_text(json.dumps({
                "id": "123", "fase": "frenado", "worktree": "/wt",
                "tracker": {"repo": "frontends"}, "ultimoGate": "test",
                "esperando": ["criterio de e2e"], "actualizado": "2026-11-11T12:00:00Z",
            }))
            Path(d, "roto.json").write_text("{")
            filas, avisos = bx.leer_reloj(Path(d))
        self.assertEqual(filas[0]["repo"], "frontends")
        self.assertEqual(filas[0]["esperando"], ["criterio de e2e"])
        self.assertTrue(avisos)

    def test_panel_json_sigue_si_orca_falla(self):
        with mock.patch.object(bx, "orca", side_effect=bx.BoxError("error_interno", "orca caido")):
            datos = bx.armar_panel(Path("/no/existe-reloj"))
        self.assertEqual(datos["sesiones"], [])
        self.assertTrue(any("orca caido" in a for a in datos["avisos"]))
        self.assertTrue(any("boxd" in a for a in datos["avisos"]))

    def test_servir_responde_html_y_json(self):
        payload = {"ts": "t", "sesiones": [bx.proyectar_worktree(WT)], "reloj": [], "avisos": []}
        httpd = bx.panel_httpd(lambda: payload, 0)
        hilo = threading.Thread(target=httpd.serve_forever, daemon=True)
        hilo.start()
        puerto = httpd.server_address[1]
        try:
            html = urllib.request.urlopen(f"http://127.0.0.1:{puerto}/", timeout=2).read()
            api = json.load(urllib.request.urlopen(f"http://127.0.0.1:{puerto}/api/panel", timeout=2))
        finally:
            httpd.shutdown()
            hilo.join(timeout=2)
        self.assertIn(b"Cajas", html)
        self.assertEqual(api["sesiones"][0]["repo"], "frontends")


class PanelEtapa(unittest.TestCase):
    """La caja expone su etapa y se junta con la sesion de Orca por el path del worktree."""

    def test_etapa_corrida_y_union_con_la_sesion(self):
        import json, tempfile
        from pathlib import Path
        from unittest import mock
        with tempfile.TemporaryDirectory() as d:
            wt = Path(d, "wt"); wt.mkdir()
            Path(d, "9.json").write_text(json.dumps({
                "id": "9", "fase": "trabajando", "worktree": str(wt), "tracker": {"repo": "repo-demo"},
                "actividad": {"etapa": "e2e", "detalle": "e2e/alta.spec.ts", "desde": "2026-11-11T10:00:00Z",
                              "archivos": {"codigo": 3, "e2e": 1}},
                "corrida": {"tipo": "paso", "inicio": "2026-11-11T09:59:00Z", "ms": 1200, "codigo": "",
                            "gates": [{"nombre": "lint", "exit": 0, "ms": 1200, "verde": True}]}}))
            orca = {"worktrees": [{"worktreeId": "w1", "path": str(wt), "branch": "refs/heads/feature/us-9",
                                   "repo": "repo-demo", "displayName": "us 9", "liveTerminalCount": 1}]}
            with mock.patch.object(bx, "orca", return_value=orca):
                p = bx.armar_panel(Path(d))
        fila = p["reloj"][0]
        self.assertEqual((fila["etapa"], fila["detalle"], fila["archivos"]["codigo"]), ("e2e", "e2e/alta.spec.ts", 3))
        self.assertEqual(fila["corrida"]["gates"], [{"nombre": "lint", "verde": True, "ms": 1200}])
        self.assertEqual(fila["sesion"]["nombre"], "us 9")
        self.assertEqual(p["sesiones"][0]["caja"], {"wi": "9", "fase": "trabajando", "etapa": "e2e"})

    def test_cache_arma_una_sola_vez(self):
        n = []
        leer = bx.con_cache(lambda: n.append(1) or {"x": len(n)}, segundos=60)
        self.assertEqual([leer()["x"], leer()["x"], leer()["x"]], [1, 1, 1])


ORG = "https://dev.azure.com/org-demo"
AZ = json.dumps([
    {"pullRequestId": 11, "title": "Uno", "isDraft": False, "sourceRefName": "refs/heads/feature/1-a",
     "targetRefName": "refs/heads/qa", "reviewers": [{"vote": 10}, {"vote": 0}]},
    {"pullRequestId": 12, "title": "Dos", "isDraft": False, "sourceRefName": "refs/heads/feature/2-b",
     "targetRefName": "refs/heads/qa", "reviewers": [{"vote": 0}, {"vote": -5}, {"vote": 10, "isContainer": True}]},
    {"pullRequestId": 13, "title": "Tres", "isDraft": True, "sourceRefName": "refs/heads/feature/3-c",
     "targetRefName": "refs/heads/qa", "reviewers": []},
    {"pullRequestId": 14, "title": "Cuatro", "isDraft": False, "sourceRefName": "refs/heads/feature/4-d",
     "targetRefName": "refs/heads/qa", "reviewers": [{"vote": 0}]},
])
GH = json.dumps([
    {"number": 7, "title": "Gh uno", "url": "https://github.com/o/r/pull/7", "headRefName": "feature/7",
     "baseRefName": "main", "isDraft": False, "reviewDecision": "APPROVED"},
    {"number": 8, "title": "Gh dos", "url": "https://github.com/o/r/pull/8", "headRefName": "feature/8",
     "baseRefName": "main", "isDraft": False, "reviewDecision": "CHANGES_REQUESTED"},
])


def cp(rc=0, out="", err=""):
    return mock.Mock(returncode=rc, stdout=out, stderr=err)


class PrsPorAprobar(unittest.TestCase):
    def test_lista_de_azure_con_votos_y_url(self):
        prs = bx.prs_de_azure(AZ, ORG, "Mi Proyecto", "repo-x")
        self.assertEqual([p["estado"] for p in prs], ["aprobado", "cambios", "borrador", "esperando"])
        self.assertEqual(prs[0]["origen"], "feature/1-a")
        self.assertEqual(prs[0]["destino"], "qa")
        self.assertEqual(prs[0]["aprobaciones"], 1)
        self.assertEqual(prs[0]["url"], f"{ORG}/Mi%20Proyecto/_git/repo-x/pullrequest/11")
        self.assertEqual(prs[1]["aprobaciones"], 0)  # el voto de un grupo no cuenta

    def test_lista_de_github(self):
        prs = bx.prs_de_github(GH)
        self.assertEqual([(p["id"], p["estado"], p["origen"]) for p in prs],
                         [(7, "aprobado", "feature/7"), (8, "cambios", "feature/8")])

    def test_lee_el_repo_con_el_cli_simulado(self):
        with mock.patch.object(bx, "sh", return_value=cp(out=AZ)) as sh:
            fila = bx.leer_prs_repo(("azure", ORG, "P", "r"))
        self.assertTrue(fila["ok"])
        self.assertEqual(len(fila["prs"]), 4)
        self.assertEqual(sh.call_args[0][0][:4], ["az", "repos", "pr", "list"])
        with mock.patch.object(bx, "sh", return_value=cp(out=GH)) as sh:
            fila = bx.leer_prs_repo(("github", "", "", "o/r"))
        self.assertEqual(sh.call_args[0][0][:3], ["gh", "pr", "list"])
        self.assertEqual(len(fila["prs"]), 2)

    def test_cli_ausente_o_con_error_no_rompe(self):
        falta = bx.BoxError("dependencia_faltante", "no esta instalado: az")
        with mock.patch.object(bx, "sh", side_effect=falta):
            f = bx.leer_prs_repo(("azure", ORG, "P", "r"))
        self.assertEqual((f["ok"], f["error"], f["prs"]), (False, "no esta instalado az", []))
        with mock.patch.object(bx, "sh", return_value=cp(rc=1, err="ERROR: Please run 'az login' to setup account.")):
            f = bx.leer_prs_repo(("azure", ORG, "P", "r"))
        self.assertFalse(f["ok"])
        self.assertEqual(f["error"], "sin sesion (az login)")
        with mock.patch.object(bx, "sh", return_value=cp(rc=1, err="boom token=abc123secret")):
            f = bx.leer_prs_repo(("github", "", "", "o/r"))
        self.assertNotIn("abc123secret", f["error"])
        with mock.patch.object(bx, "sh", return_value=cp(out="no es json")):
            self.assertEqual(bx.leer_prs_repo(("github", "", "", "o/r"))["error"], "respuesta ilegible")

    def test_asocia_caja_y_pr_por_rama(self):
        trk = {"provider": "azure", "repo": "repo-x", "orgUrl": ORG, "project": "P"}
        cajas = [
            {"id": "1", "fase": "listo", "rama": "feature/1-a", "tracker": trk},
            {"id": "9", "fase": "listo", "rama": "feature/9-ya-mergeado", "tracker": trk},
            {"id": "5", "fase": "listo", "rama": "feature/5", "tracker": {**trk, "repo": "otro"}},
            {"id": "6", "fase": "trabajando", "tracker": trk},
        ]
        repos = [{
            **{"provider": "azure", "orgUrl": ORG, "project": "P", "repo": "repo-x"}, "ok": True, "error": "",
            "prs": bx.prs_de_azure(AZ, ORG, "P", "repo-x")}]
        bx.asociar_prs(cajas, repos)
        self.assertEqual(cajas[0]["prEstado"], "abierto")
        self.assertEqual(cajas[0]["pr"]["id"], 11)
        self.assertEqual(cajas[1]["prEstado"], "cerrado")
        self.assertEqual(cajas[2]["prEstado"], "desconocido")  # repo sin lectura: no se afirma nada
        self.assertEqual(cajas[3]["prEstado"], "desconocido")  # sin rama
        self.assertEqual(repos[0]["prs"][0]["wi"], ["1"])
        bx.asociar_prs(cajas, repos)  # el panel arma seguido: repetir no duplica el WI
        self.assertEqual(repos[0]["prs"][0]["wi"], ["1"])

    def test_repos_distintos_de_los_trackers(self):
        t = {"provider": "azure", "repo": "a", "orgUrl": ORG, "project": "P"}
        cajas = [{"tracker": t}, {"tracker": dict(t)}, {"tracker": {**t, "repo": "b"}}, {"tracker": {"repo": "x"}}, {}]
        self.assertEqual(bx.repos_de_cajas(cajas), [("azure", ORG, "P", "a"), ("azure", ORG, "P", "b")])

    def test_fondo_cachea_y_el_panel_expone_prs(self):
        llamadas = []
        k = ("github", "", "", "o/r")
        fondo = bx.PrsDeFondo(cada=60, leer=lambda x: llamadas.append(x) or {
            "provider": "github", "orgUrl": "", "project": "", "repo": "o/r", "ok": True, "error": "", "prs": bx.prs_de_github(GH)})
        fondo.pedir([k])
        self.assertIsNone(fondo.foto()[0]["ok"])  # todavia leyendo
        fondo.refrescar(); fondo.refrescar()
        self.assertEqual(len(llamadas), 1)
        cajas = [{"id": "7", "fase": "listo", "rama": "feature/7", "nodo": "mac",
                  "tracker": {"provider": "github", "repo": "o/r"}}]
        with mock.patch.object(bx, "orca", side_effect=bx.BoxError("error_interno", "x")), \
             mock.patch.object(bx, "cajas_locales", return_value=(cajas, {"nombre": "mac"})):
            p = bx.armar_panel(Path("/no/existe-reloj"), con_metricas=True, prs_fondo=fondo)
        self.assertEqual([x["id"] for x in p["prs"][0]["prs"]], [7, 8])
        self.assertEqual(p["cajas"][0]["pr"]["id"], 7)


class SugerenciasDeNodos(unittest.TestCase):
    def test_caja_en_cola_y_otro_nodo_con_lugar(self):
        nodos = [{"nombre": "nodo-a", "alcanzable": True, "capacidad": {"libresMb": 900}},
                 {"nombre": "nodo-b", "alcanzable": True, "capacidad": {"libresMb": 8100}},
                 {"nombre": "mac", "alcanzable": False}]
        cajas = [{"id": "12399", "nodo": "nodo-a", "cola": {"posicion": 2, "motivo": "memoria: pide 4,9 GB"}},
                 {"id": "12400", "nodo": "nodo-a"}]
        av = bx.sugerencias_de_nodos(nodos, cajas)
        self.assertEqual(av, ["box-12399 en cola en nodo-a (posicion 2); nodo-b tiene 7,9 GB libres: "
                              "el trabajo nuevo puede ir ahi (worker alta --nodo nodo-b)"])

    def test_sin_otro_nodo_mejor_solo_dice_la_cola(self):
        nodos = [{"nombre": "nodo-a", "alcanzable": True, "capacidad": {"libresMb": 900}},
                 {"nombre": "nodo-b", "alcanzable": True, "capacidad": {"libresMb": 1200}}]
        av = bx.sugerencias_de_nodos(nodos, [{"id": "1", "nodo": "nodo-a", "cola": {"posicion": 1, "motivo": "cpu"}}])
        self.assertEqual(av, ["box-1 en cola en nodo-a (posicion 1): cpu"])

    def test_nodos_viejos_sin_capacidad_no_rompen(self):
        self.assertEqual(bx.sugerencias_de_nodos([{"nombre": "nodo-b", "alcanzable": True}], []), [])
