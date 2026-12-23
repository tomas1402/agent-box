"""install.sh stops before changing anything if box.env still has the old key names."""
import os
import subprocess
import tempfile
import unittest

REPO = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


class InstallEnv(unittest.TestCase):
    def run_with(self, text, boxd_conf=""):
        with tempfile.NamedTemporaryFile("w", suffix=".env") as f:
            f.write(text)
            f.flush()
            conf = f.name + ".boxd"
            with open(conf, "w") as g:
                g.write(boxd_conf)
            self.addCleanup(os.remove, conf)
            return subprocess.run(
                ["bash", os.path.join(REPO, "install.sh"), "--node", "nodo-a", "--check"],
                env={**os.environ, "BOX_ENV_FILE": f.name, "BOXD_CONF_FILE": conf}, capture_output=True, text=True, timeout=30)

    def test_old_names_stop_it_and_are_listed(self):
        r = self.run_with("NODO=nodo-a\nMEM_GB=12\nexport RED=net\nGC_APLICAR=--aplicar\n")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("old key names: NODO RED GC_APLICAR", r.stderr)

    def test_old_gc_value_stops_it(self):
        r = self.run_with("GC_APPLY=--aplicar\n")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("GC_APPLY must be empty or --apply", r.stderr)

    def test_old_boxd_conf_stops_it(self):
        r = self.run_with("GC_APPLY=--apply\n", "estado-dir=/x\noutput=ejecutar\ndocker=true\n")
        self.assertEqual(r.returncode, 2, r.stderr)
        self.assertIn("boxd would not start: estado-dir= output=ejecutar", r.stderr)

    def test_the_example_is_accepted(self):
        with open(os.path.join(REPO, "config", "box.env.nodo-a.example")) as f:
            r = self.run_with(f.read())
        self.assertNotIn("Nothing was changed", r.stderr)


if __name__ == "__main__":
    unittest.main()
