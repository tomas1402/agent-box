package reloj

import "testing"

func TestEnfriarPermitido(t *testing.T) {
	soloInit := []string{"docker-init", "tini", "sleep infinity", "sshd"}
	casos := []struct {
		nombre          string
		etapa           Etapa
		haySesion       bool
		publicarEnCurso bool
		procesos        []string
		quiero          bool
	}{
		{"inactiva y vacía", EtapaInactiva, false, false, nil, true},
		{"inactiva con sesión pero solo init", EtapaInactiva, true, false, soloInit, true},
		{"sin sesión aunque la etapa sea código", EtapaCodigo, false, false, soloInit, true},
		{"sin sesión y sin etapa", "", false, false, nil, true},
		{"editando con sesión", EtapaCodigo, true, false, nil, false},
		{"e2e con sesión", EtapaE2E, true, false, []string{"sleep", "sshd"}, false},
		{"lock de publicar", EtapaInactiva, false, true, nil, false},
		{"lock aunque no haya sesión ni agente", EtapaCodigo, false, true, soloInit, false},
		{"etapa gates", EtapaGates, false, false, nil, false},
		{"etapa publicando", EtapaPublicando, false, false, soloInit, false},
		{"gates con sesión", EtapaGates, true, false, nil, false},
		{"claude pelado", EtapaInactiva, false, false, []string{"claude"}, false},
		{"claude con args", EtapaInactiva, true, false, []string{"sleep", "claude --plugin-dir x"}, false},
		{"binario claude", EtapaInactiva, false, false, []string{"/usr/local/bin/claude"}, false},
		{"codex", EtapaCodigo, false, false, []string{"codex"}, false},
		{"codex con path", EtapaInactiva, false, false, []string{"/usr/bin/codex exec"}, false},
		{"orcad por comm", EtapaInactiva, false, false, []string{"orcad"}, false},
		{"orcad de orca", EtapaInactiva, false, false, []string{"MainThread", "/home/agent/.orca-remote/runtimes/node-x/bin/node orcad"}, false},
		{"ruta .orca-remote sin la palabra suelta", EtapaInactiva, false, false, []string{"/home/agent/.orca-remote/runtimes/node-x/bin/node"}, false},
		{"init no es agente", EtapaInactiva, false, false, []string{"docker-init", "tini", "sleep", "sshd"}, true},
		{"node y jest no son agente", EtapaCodigo, false, false, []string{"node", "jest", "npm"}, true},
		{"un path que nombra claude no es el binario", EtapaCodigo, false, false, []string{"node src/claude/index.js"}, true},
		{"línea vacía", EtapaInactiva, false, false, []string{"", "  "}, true},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			got := EnfriarPermitido(c.etapa, c.haySesion, c.publicarEnCurso, c.procesos)
			if got != c.quiero {
				t.Errorf("EnfriarPermitido(%q, sesion=%v, publicar=%v, %q) = %v, quería %v",
					c.etapa, c.haySesion, c.publicarEnCurso, c.procesos, got, c.quiero)
			}
		})
	}
}
