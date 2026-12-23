import datetime as dt
import json
import tempfile
import threading
import unittest
import urllib.request
from pathlib import Path

from _comun import cargar_boxctl

bx = cargar_boxctl()
sh = bx.shipeo

T0 = dt.datetime(2026, 11, 12, 15, 0, tzinfo=dt.timezone.utc)


def iso(m: float) -> str:
    return (T0 + dt.timedelta(minutes=m)).isoformat()


JEST = {"testResults": [{"name": "/w/test/pago.e2e-spec.ts", "assertionResults": [
    {"fullName": "pago AC1 rechazo: reintenta", "status": "passed", "duration": 10},
    {"fullName": "pago AC2 aprobado", "status": "failed", "duration": 5},
    {"fullName": "pago sin id", "status": "passed"}]}]}

PLAYWRIGHT = {"suites": [{"title": "corte.spec.ts", "file": "corte.spec.ts", "specs": [], "suites": [
    {"title": "Emitir", "specs": [{"title": "AC3 se corta la conexion", "ok": True, "tests": [
        {"status": "expected", "projectName": "chromium", "results": [{"duration": 900, "attachments": [
            {"name": "screenshot", "contentType": "image/png", "path": "/w/test-results/a.png"}]}]}]}]}]}]}

PASOS = {"ok": True, "pasos": [{"nombre": "Ns.Tests.Api.PagoE2E.AC4_se_paga(x: 1)", "ok": True, "resultado": "Passed"}]}


class Reportes(unittest.TestCase):
    def test_jest(self):
        r = sh.leer_reporte(JEST)
        self.assertEqual((r["formato"], r["total"], r["pasaron"], r["fallaron"]), ("jest", 3, 2, 1))
        self.assertEqual(r["pruebas"][0]["archivo"], "pago.e2e-spec.ts")

    def test_playwright_con_adjuntos(self):
        r = sh.leer_reporte(PLAYWRIGHT)
        self.assertEqual((r["formato"], r["pasaron"]), ("playwright", 1))
        self.assertIn("AC3", r["pruebas"][0]["titulo"])
        self.assertEqual(r["pruebas"][0]["adjuntos"], ["/w/test-results/a.png"])

    def test_pasos_de_dotnet(self):
        r = sh.leer_reporte(PASOS)
        self.assertEqual(r["pasaron"], 1)
        self.assertIn("AC4", r["pruebas"][0]["titulo"])

    def test_formato_desconocido(self):
        self.assertIsNone(sh.leer_reporte({"otra": 1}))


class Criterios(unittest.TestCase):
    def test_lista_html_se_numera(self):
        acs = sh.parsear_ac("<ul><li>DADO x <b>ENTONCES</b> y</li><li>&nbsp;</li><li>otro</li></ul>")
        self.assertEqual([a["id"] for a in acs], ["AC1", "AC2"])
        self.assertEqual(acs[0]["texto"], "DADO x ENTONCES y")

    def test_respeta_el_id_del_texto(self):
        acs = sh.parsear_ac("<div>CA 3 - uno</div><div>AC-5: dos</div>")
        self.assertEqual([a["id"] for a in acs], ["AC3", "AC5"])

    def test_cobertura_solo_con_test_que_paso(self):
        acs = sh.parsear_ac("<ul><li>a</li><li>b</li><li>c</li></ul>")
        cob = sh.cobertura_ac(acs, sh.leer_reporte(JEST)["pruebas"])
        self.assertEqual([(c["id"], c["cubierto"], c["falla"]) for c in cob],
                         [("AC1", True, False), ("AC2", False, True), ("AC3", False, False)])

    def test_ac10_no_cubre_ac1(self):
        cob = sh.cobertura_ac([{"id": "AC1", "texto": ""}], [{"titulo": "AC10 algo", "estado": "paso"}])
        self.assertFalse(cob[0]["cubierto"])


def caja_lista(**kw):
    c = {"id": "1", "fase": "listo", "rama": "feature/1", "corrida": {"tipo": "publicar", "gates": [
        {"nombre": "test", "verde": True, "exit": 0}, {"nombre": "e2e", "verde": True, "exit": 0}]},
        "veredicto": {"aprobado": True, "sha": "abc12345"},
        "pr": {"id": 7, "estado": "esperando", "head": "abc12345", "borrador": False}, "prEstado": "abierto"}
    c.update(kw)
    return c


class Veredicto(unittest.TestCase):
    def setUp(self):
        self.wi = {"tipo": "User Story", "ac": [{"id": "AC1", "texto": "x"}]}
        self.ev = {"e2e": sh.leer_reporte({"testResults": [{"name": "a", "assertionResults": [
            {"fullName": "AC1 ok", "status": "passed"}]}]})}

    def v(self, c, wi=None, ev=None):
        wi, ev = wi or self.wi, ev or self.ev
        return sh.veredicto(c, wi, ev, sh.cobertura_ac(wi.get("ac") or [], ev["e2e"]["pruebas"]))

    def test_todo_verde_es_shipear(self):
        self.assertEqual(self.v(caja_lista())["veredicto"], "shipear")

    def test_revision_sobre_otro_commit_es_mirar(self):
        r = self.v(caja_lista(pr={"id": 7, "estado": "esperando", "head": "fff00000"}))
        self.assertEqual(r["veredicto"], "mirar")
        self.assertIn("fff00000", r["chips"]["revision"]["texto"])

    def test_preexistentes_es_mirar(self):
        c = caja_lista()
        c["corrida"]["gates"][0]["exit"] = 1
        self.assertEqual(self.v(c)["chips"]["gates"]["estado"], "duda")

    def test_ac_sin_test_no_es_shipear(self):
        wi = {"tipo": "User Story", "ac": [{"id": "AC1", "texto": "x"}, {"id": "AC2", "texto": "y"}]}
        r = self.v(caja_lista(), wi=wi)
        self.assertEqual((r["veredicto"], r["chips"]["ac"]["texto"]), ("mirar", "1/2 AC with a test"))

    def test_sin_leer_nunca_es_verde(self):
        r = sh.veredicto(caja_lista(), None, None, None)
        self.assertEqual(r["veredicto"], "incompleta")

    def test_informe_ausente_no_se_aprueba(self):
        c = caja_lista(reglas={"informe": True})
        r = self.v(c)
        self.assertEqual(r["veredicto"], "incompleta")
        self.assertEqual(r["chips"]["informe"]["estado"], "falta")

    def test_informe_viejo_frena(self):
        c = caja_lista(reglas={"informe": True})
        ev = dict(self.ev)
        ev["informeHtml"] = True
        ev["informeViejo"] = True
        r = self.v(c, ev=ev)
        self.assertEqual(r["veredicto"], "frena")

    def test_e2e_rojo_frena(self):
        r = self.v(caja_lista(), ev={"e2e": sh.leer_reporte(JEST)})
        self.assertEqual(r["veredicto"], "frena")


class Actividad(unittest.TestCase):
    AHORA = T0 + dt.timedelta(minutes=120)

    def test_cpu_alta_gana_a_inactiva(self):
        c = {"fase": "trabajando", "actividad": {"etapa": "inactiva", "ultimoCambio": iso(0)},
             "metricas": {"viva": True, "cpuPct": 251}}
        a = sh.actividad(c, self.AHORA)
        self.assertEqual(a["tono"], "activo")
        self.assertIn("251", a["palabra"])

    def test_sin_cpu_ni_archivos_mucho_tiempo_es_estancada(self):
        c = {"fase": "trabajando", "actividad": {"etapa": "inactiva", "ultimoCambio": iso(0)},
             "actualizado": iso(1), "metricas": {"viva": True, "cpuPct": 0.1}}
        self.assertEqual(sh.actividad(c, self.AHORA)["palabra"], "stalled")

    def test_sin_contenedor_es_apagada(self):
        c = {"fase": "trabajando", "actividad": {"etapa": "codigo"}, "metricas": {"viva": False}}
        self.assertEqual(sh.actividad(c, self.AHORA)["tono"], "apagado")

    def test_agente_de_orca(self):
        base = {"fase": "trabajando", "actividad": {"etapa": "inactiva", "ultimoCambio": iso(100)},
                "metricas": {"viva": True, "cpuPct": 0}}
        self.assertEqual(sh.actividad({**base, "sesionAgente": "working"}, self.AHORA)["tono"], "activo")
        self.assertEqual(sh.actividad({**base, "sesionAgente": "done"}, self.AHORA)["palabra"], "the agent finished without publishing")

    def test_agente_esperando(self):
        c = {"fase": "trabajando", "actividad": {"etapa": "inactiva", "ultimoCambio": iso(100)},
             "metricas": {"viva": True, "cpuPct": 0}, "sesionAgente": "waiting"}
        self.assertEqual(sh.actividad(c, self.AHORA)["tono"], "atencion")


AMBIENTE_WI = {
    "*": {"campo": "Custom.Ambiente", "orden": ["", "1-Local", "2-Dev", "3-QA", "4-Prod"], "qa": "3-QA", "prod": "4-Prod"},
    "Bug": {"campo": "Custom.Amb", "orden": ["", "Dev", "QA", "Prod", "Todos"], "qa": "QA", "prod": "Prod"},
}
BUMPS = [
    {"imagen": "acme/api", "ref": "registry/acme/api:222-qa", "tag": "222-qa", "build": 222, "fecha": iso(-10)},
    {"imagen": "acme/api", "ref": "registry/acme/api:223-qa", "tag": "223-qa", "build": 223, "fecha": iso(5)},
    {"imagen": "acme/web", "ref": "registry/acme/web:110-qa", "tag": "110-qa", "build": 110, "fecha": iso(6)},
]


def argo(imgs, health="Healthy", rec=None):
    return {"sync": "Synced", "health": health, "imagenes": imgs, "recursos": rec or {}}


class Deploy(unittest.TestCase):
    def test_parsear_bump(self):
        b = sh.parsear_bump("Update acme/api image to registry.example.com/acme/api:226-qa")
        self.assertEqual((b["build"], b["tag"]), (226, "226-qa"))
        self.assertIsNone(sh.parsear_bump("NetPol PROD"))

    def test_sin_imagen_a_los_20_min_alerta(self):
        s = sh.seguir_ambiente(iso(10), "api", BUMPS[:1], argo([]), T0 + dt.timedelta(minutes=35))
        self.assertEqual((s["paso"], s["tono"]), ("construyendo", "atencion"))

    def test_primer_bump_posterior_al_merge(self):
        s = sh.seguir_ambiente(iso(0), "api", BUMPS, argo(["h/acme/api:223-qa"]), T0 + dt.timedelta(minutes=20))
        self.assertEqual((s["paso"], s["build"]), ("sano", 223))

    def test_registros_distintos_mismo_servicio(self):
        self.assertTrue(sh._sufijo_imagen("registry.example.org/acme-prod/api:19-prod", "api"))
        self.assertFalse(sh._sufijo_imagen("registry.example.org/acme-prod/api-x:19-prod", "api"))

    def test_deployment_degradado_y_dos_builds(self):
        rec = {"api": {"health": "Degraded", "sync": "Synced", "mensaje": "exceeded its progress deadline"}}
        s = sh.seguir_ambiente(iso(0), "api", BUMPS, argo(["h/x/api:223-qa", "h/x/api:224-qa"], "Degraded", rec),
                               T0 + dt.timedelta(minutes=30))
        self.assertEqual(s["paso"], "desplegando")
        self.assertIn("progress deadline", s["texto"])
        self.assertIn("223 and 224", s["texto"])

    def test_salud_del_servicio_no_de_la_app(self):
        rec = {"web": {"health": "Healthy", "sync": "Synced"}, "api": {"health": "Degraded", "sync": "Synced"}}
        s = sh.seguir_ambiente(iso(0), "web", BUMPS, argo(["h/x/web:110-qa"], "Degraded", rec), T0 + dt.timedelta(minutes=30))
        self.assertEqual(s["paso"], "sano")

    def test_tarjeta_atrasada_propone_y_adelantada_avisa(self):
        conf = {"repos": {"r": {"servicios": [{"imagen": "api"}], "qa": {"argo": "app"}}}, "ambienteWI": AMBIENTE_WI}
        c = {"id": "1", "fase": "listo", "rama": "f/1", "tracker": {"repo": "r"}, "pr": None}
        merges = {("r", "f/1"): {"id": 9, "estado": "mergeado", "mergeado": iso(0)}}
        bumps = {("r", "qa"): BUMPS}
        # 223 llego 5 min despues del merge: pudo arrancar antes. Sano, pero no mueve la tarjeta.
        dudoso = {"app": argo(["h/x/api:223-qa"])}
        d = sh.despliegue(c, {"tipo": "User Story", "env": "2-Dev"}, merges, conf, bumps, dudoso, T0 + dt.timedelta(minutes=30))
        self.assertEqual(d["ambientes"]["qa"]["paso"], "sano")
        self.assertFalse(d["ambientes"]["qa"]["seguro"])
        self.assertIsNone(d["propuesta"])
        # Corre un build posterior (224): seguro, propone 3-QA.
        sano = {"app": argo(["h/x/api:224-qa"])}
        d = sh.despliegue(c, {"tipo": "User Story", "env": "2-Dev"}, merges, conf, bumps, sano, T0 + dt.timedelta(minutes=30))
        self.assertEqual(d["propuesta"], {"campo": "Custom.Ambiente", "de": "2-Dev", "a": "3-QA"})
        d = sh.despliegue(c, {"tipo": "Bug", "env": "QA"}, merges, conf, bumps, {"app": argo(["h/x/api:222-qa"])},
                          T0 + dt.timedelta(minutes=30))
        self.assertIsNone(d["propuesta"])
        self.assertIn("not seen healthy", d["tarjeta"]["aviso"])

    def test_tarjeta_sin_ambiente_configurado_no_propone(self):
        conf = {"repos": {"r": {"servicios": [{"imagen": "api"}], "qa": {"argo": "app"}}}}
        c = {"id": "1", "fase": "listo", "rama": "f/1", "tracker": {"repo": "r"}, "pr": None}
        merges = {("r", "f/1"): {"id": 9, "estado": "mergeado", "mergeado": iso(0)}}
        d = sh.despliegue(c, {"tipo": "User Story", "env": ""}, merges, conf, {("r", "qa"): BUMPS},
                          {"app": argo(["h/x/api:224-qa"])}, T0 + dt.timedelta(minutes=30))
        self.assertEqual(d["ambientes"]["qa"]["paso"], "sano")
        self.assertIsNone(d["propuesta"])
        self.assertTrue(d["tarjeta"]["sinConfigurar"])

    def test_proyectar_wi_lee_el_campo_configurado(self):
        crudo = {"id": 7, "fields": {"System.WorkItemType": "Bug", "Custom.Amb": "QA", "Custom.Ambiente": "1-Local"}}
        w = sh.proyectar_wi(crudo, {"ambienteWI": AMBIENTE_WI})
        self.assertEqual((w["campoEnv"], w["env"]), ("Custom.Amb", "QA"))
        self.assertIsNone(sh.proyectar_wi(crudo)["campoEnv"])

    def test_mover_tarjeta_sin_aplicar_no_corre_nada(self):
        r = sh.mover_env_tarjeta("https://dev.azure.com/o", "5", "Custom.Ambiente", "3-QA")
        self.assertFalse(r["aplicado"])
        self.assertIn("Custom.Ambiente=3-QA", r["comando"])

    def test_release_a_main_marca_prod(self):
        crudo = [
            {"pullRequestId": 1, "status": "completed", "sourceRefName": "refs/heads/f/1", "targetRefName": "refs/heads/qa", "closedDate": iso(0)},
            {"pullRequestId": 2, "status": "completed", "sourceRefName": "refs/heads/qa", "targetRefName": "refs/heads/main", "closedDate": iso(60)},
            {"pullRequestId": 3, "status": "abandoned", "sourceRefName": "refs/heads/f/2", "targetRefName": "refs/heads/qa"},
        ]
        orig = sh._run
        sh._run = lambda *a, **k: (0, json.dumps(crudo), "")
        try:
            r = sh.leer_merges("o", "p", "r")
        finally:
            sh._run = orig
        self.assertEqual(r["ramas"]["f/1"]["enProd"], {"fecha": iso(60)})
        self.assertEqual(r["ramas"]["f/2"]["estado"], "abandonado")


class Recordar(unittest.TestCase):
    def test_merge_visto_sobrevive_a_la_ventana(self):
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "m.json"
            s1 = sh.Seguimiento(conf={}, archivo_merges=f)
            s1.recordar_merges("r", {"f/1": {"id": 9, "estado": "mergeado", "mergeado": iso(0)}})
            s2 = sh.Seguimiento(conf={}, archivo_merges=f)
            self.assertEqual(s2.merges_vistos[("r", "f/1")]["id"], 9)


class Galeria(unittest.TestCase):
    def test_parsear_y_ac_del_nombre(self):
        g = sh.parsear_galeria("120 1794500000 AC2-reintentar.png\n9 1794500100 notas/AC1_respuesta.json\n"
                               "5 1794500200 ../fuera.png\n5 1794500200 x.exe\n5 1794500200 .oculto.png\n")
        self.assertEqual([x["nombre"] for x in g], ["notas/AC1_respuesta.json", "AC2-reintentar.png"])
        self.assertEqual(g[1]["ac"], ["AC2"])
        self.assertEqual(g[1]["tipo"], "imagen")

    def test_nombres_peligrosos(self):
        for n in ["../x.png", "/etc/passwd", "a/../../b.png", "a;rm.png", "a/b/c/d.png"]:
            self.assertFalse(sh.nombre_galeria_valido(n), n)
        self.assertTrue(sh.nombre_galeria_valido("AC1 pago/captura-1.png"))

    def test_lee_evidencia_local_de_punta_a_punta(self):
        with tempfile.TemporaryDirectory() as wt:
            (Path(wt) / ".caja" / "evidencia").mkdir(parents=True)
            (Path(wt) / ".caja" / "e2e.json").write_text(json.dumps(JEST))
            (Path(wt) / ".caja" / "evidencia" / "AC1-ok.png").write_bytes(b"\x89PNG")
            c = {"id": "1", "worktree": wt, "e2e": ".caja/e2e.json"}
            ev = sh.leer_evidencia(c, None)
            self.assertEqual(ev["e2e"]["pasaron"], 2)
            self.assertEqual([x["nombre"] for x in ev["galeria"]], ["AC1-ok.png"])
            self.assertEqual(sh.leer_archivo_galeria(c, "AC1-ok.png", None), (b"\x89PNG", "image/png"))
            self.assertIsNone(sh.leer_archivo_galeria(c, "../e2e.json", None))


class Ciclo(unittest.TestCase):
    def test_columnas(self):
        self.assertEqual(bx.ciclo({"fase": "trabajando"}), "caja")
        self.assertEqual(bx.ciclo({"fase": "listo", "deploy": {"etapa": "por-aprobar"}}), "aprobar")
        self.assertEqual(bx.ciclo({"fase": "listo", "deploy": {"etapa": "qa:sano"}}), "deploy")
        self.assertEqual(bx.ciclo({"fase": "listo", "deploy": {"etapa": "en-prod"}}), "archivo")
        self.assertEqual(bx.ciclo({"fase": "listo", "archivada": True}), "archivo")
        self.assertEqual(bx.ciclo({"fase": "trabajando", "medicion": True}), "medicion")
        self.assertEqual(bx.ciclo({"fase": "cerrado", "deploy": {"etapa": "qa:sano"}}), "deploy")
        self.assertEqual(bx.ciclo({"fase": "cerrado", "deploy": {"etapa": "en-prod"}}), "archivo")
        self.assertEqual(sh.actividad({"fase": "cerrado"})["tono"], "listo")

    def test_sesion_por_prefijo(self):
        ses = [{"path": "/w/remote", "nombre": "a"}, {"path": "/w/remote/sub", "nombre": "b"}, {"path": "/w/remote2", "nombre": "c"}]
        self.assertEqual(bx.sesion_de("/w/remote/sub/x", ses)["nombre"], "b")
        self.assertEqual(bx.sesion_de("/w/remote/y", ses)["nombre"], "a")
        self.assertIsNone(bx.sesion_de("/w/otro", ses))


class Http(unittest.TestCase):
    def test_detalle_galeria_y_archivar(self):
        archivadas = []
        httpd = bx.panel_httpd(lambda: {"cajas": []}, 0,
                               detalle=lambda n, i: {"id": i, "nodo": n} if i == "5" else None,
                               al_archivar=lambda k, si: archivadas.append((k, si)),
                               galeria=lambda n, i, nom: (b"img", "image/png") if nom == "AC1 a.png" else None)
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        try:
            base = f"http://127.0.0.1:{port}"
            self.assertEqual(json.load(urllib.request.urlopen(base + "/api/caja/nodo-a/5"))["nodo"], "nodo-a")
            r = urllib.request.urlopen(base + "/api/evidencia/nodo-a/5/AC1%20a.png")
            self.assertEqual((r.read(), r.headers["Content-Type"]), (b"img", "image/png"))
            with self.assertRaises(urllib.error.HTTPError):
                urllib.request.urlopen(base + "/api/evidencia/nodo-a/5/otra.png")
            urllib.request.urlopen(urllib.request.Request(base + "/api/archivar/nodo-a/5", method="POST"))
            urllib.request.urlopen(urllib.request.Request(base + "/api/archivar/nodo-a/5?deshacer=1", method="POST"))
            self.assertEqual(archivadas, [("nodo-a/5", True), ("nodo-a/5", False)])
            with self.assertRaises(urllib.error.HTTPError) as e:
                urllib.request.urlopen(urllib.request.Request(base + "/api/archivar/nodo-a/5", method="POST",
                                                              headers={"Origin": "http://malo.example"}))
            self.assertEqual(e.exception.code, 403)
        finally:
            httpd.shutdown()



class Aprobar(unittest.TestCase):
    def caja(self, v="shipear"):
        return {"id": "5", "nodo": "nodo-a", "pr": {"id": 1144, "url": "u", "estado": "esperando"},
                "shipeo": {"veredicto": v, "motivos": []},
                "tracker": {"provider": "azure", "orgUrl": "https://dev.azure.com/o", "repo": "r"}}

    def test_sin_aplicar_solo_muestra_el_voto(self):
        r = bx.aprobar_caja(self.caja(), "cli")
        self.assertTrue(r["ok"])
        self.assertFalse(r["aplicado"])
        self.assertIn("set-vote", r["comando"])
        self.assertIn("--vote approve", r["comando"])
        self.assertNotIn("complete", r["comando"])

    def test_frena_o_incompleta_no_se_aprueba(self):
        for v in ("frena", "incompleta", None):
            self.assertFalse(bx.aprobar_caja(self.caja(v), "cli", aplicar=True)["ok"])

    def test_aplicar_vota_y_deja_registro(self):
        llamadas = []
        orig_sh, orig_ap = bx.sh, bx.APROBACIONES
        with tempfile.TemporaryDirectory() as d:
            bx.APROBACIONES = Path(d) / "a.jsonl"
            bx.sh = lambda cmd, timeout=60, inp=None: (llamadas.append(cmd), bx.subprocess.CompletedProcess(cmd, 0, "", ""))[1]
            try:
                r = bx.aprobar_caja(self.caja("mirar"), "panel", aplicar=True)
                reg = json.loads(bx.APROBACIONES.read_text())
            finally:
                bx.sh, bx.APROBACIONES = orig_sh, orig_ap
        self.assertTrue(r["aplicado"])
        self.assertEqual(llamadas[0][:4], ["az", "repos", "pr", "set-vote"])
        self.assertEqual((reg["wi"], reg["pr"], reg["veredicto"], reg["quien"]), ("5", 1144, "mirar", "panel"))

    def test_sin_caja_que_coincida_es_error_del_contrato(self):
        class Fondo:
            cajas, nodos = [], []
            def __init__(self, *a, **k):
                pass
            def refrescar(self):
                pass
        nombres = ("dir_reloj", "PrsDeFondo", "NodosDeFondo", "leer_nodos", "armar_panel")
        orig = {n: getattr(bx, n) for n in nombres}
        orig_seg = bx.shipeo.Seguimiento
        bx.dir_reloj, bx.PrsDeFondo, bx.NodosDeFondo = (lambda _: Path(".")), Fondo, Fondo
        bx.leer_nodos, bx.armar_panel, bx.shipeo.Seguimiento = (lambda: []), (lambda *a, **k: {"cajas": []}), Fondo
        try:
            a = bx.argparse.Namespace(estado_dir="", wi=["9"], shipeables=False, aplicar=False)
            with self.assertRaises(bx.BoxError) as e:
                bx.op_aprobar(a)
        finally:
            for n, v in orig.items():
                setattr(bx, n, v)
            bx.shipeo.Seguimiento = orig_seg
        self.assertEqual(e.exception.codigo, "operacion_invalida")

    def test_http_exige_el_encabezado_del_boton(self):
        votos = []
        httpd = bx.panel_httpd(lambda: {"cajas": []}, 0, al_aprobar=lambda n, i: (votos.append(i), {"ok": True})[1])
        port = httpd.server_address[1]
        threading.Thread(target=httpd.serve_forever, daemon=True).start()
        try:
            url = f"http://127.0.0.1:{port}/api/aprobar/nodo-a/5"
            with self.assertRaises(urllib.error.HTTPError):  # sin el encabezado (un form de otra pagina)
                urllib.request.urlopen(urllib.request.Request(url, method="POST"))
            with self.assertRaises(urllib.error.HTTPError):  # otro origen
                urllib.request.urlopen(urllib.request.Request(url, method="POST", headers={
                    "X-Consentimiento": "aprobar", "Origin": "http://malo.example"}))
            urllib.request.urlopen(urllib.request.Request(url, method="POST", headers={"X-Consentimiento": "aprobar"}))
            self.assertEqual(votos, ["5"])
        finally:
            httpd.shutdown()


if __name__ == "__main__":
    unittest.main()
