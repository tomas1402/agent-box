import argparse
import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from _comun import cargar_boxctl

bx = cargar_boxctl()
AHORA = 1_900_000_000.0  # 2030


class AgentesDetenidos(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.estado = Path(d.name, "wi")
        self.marca = self.estado / "agentes" / ".nodo" / "ultimo-tic"
        self.marca.parent.mkdir(parents=True)
        conf = Path(d.name, "boxd.conf")
        conf.write_text(f"# x\nestado-dir={self.estado}\n")
        for nombre, valor in (("BOXD_CONF", conf), ("AVISADOS", Path(d.name, "avisados.json"))):
            p = mock.patch.object(bx, nombre, valor)
            p.start()
            self.addCleanup(p.stop)

    def agente(self, nombre="a", vence="2031-01-01T00:00:00Z", **estado):
        d = self.estado / "agentes" / nombre
        d.mkdir(parents=True, exist_ok=True)
        (d / "estado.json").write_text(json.dumps({"id": nombre, **estado}))
        (d / "mandato.json").write_text(json.dumps({"venceEn": vence}))

    def tic(self, hace_s):
        self.marca.touch()
        os.utime(self.marca, (AHORA - hace_s, AHORA - hace_s))

    def que(self):
        return [a["valor"] for a in bx.agentes_detenidos(momento=AHORA)]

    def test_sin_agentes_activos_no_dice_nada(self):
        self.assertEqual(self.que(), [])
        self.agente("baja", baja=True)
        self.agente("frenado", frenado="persona")
        self.agente("vencido", vence="2029-01-01T00:00:00Z")
        self.assertEqual(self.que(), [])

    def test_sin_marca_o_marca_vieja(self):
        self.agente()
        self.assertEqual(self.que(), [-1])
        self.tic(700)
        self.assertEqual(self.que(), [11])
        self.tic(599)
        self.assertEqual(self.que(), [])

    def test_el_vigia_avisa_una_vez_cada_30_minutos(self):
        self.agente()
        avisos = []
        a = argparse.Namespace(alcance="memoria", aplicar=False)
        cfg = {**bx.DEFAULTS, "WORKSPACE": "/ws", "MEM_GB": "12"}
        with mock.patch.object(bx, "leer_env", return_value=cfg), \
                mock.patch.object(bx, "inspeccionar_caja", return_value=None), \
                mock.patch.object(bx, "avisar", side_effect=lambda _c, al: avisos.append(al[0]["que"])):
            for i in range(61):  # una pasada cada 30 s
                with mock.patch.object(bx.time, "time", return_value=AHORA + 30 * i):
                    bx.op_gc(a)
        self.assertEqual(avisos, ["agentes-detenidos", "agentes-detenidos"])


if __name__ == "__main__":
    unittest.main()
