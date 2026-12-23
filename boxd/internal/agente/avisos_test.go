package agente

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func muchasDecisiones(b *banco, n int) {
	b.alta(func(m *Mandato) {
		m.Topes.AccionesPorTurno, m.Topes.AccionesPorDia, m.Topes.AvisosPorDia = 50, 500, 5
		m.Acciones[1].PorDia = 500
	})
	for i := 0; i < n; i += 50 {
		var props []Propuesta
		for j := i; j < i+50 && j < n; j++ {
			props = append(props, etiquetar(strconv.Itoa(j)))
		}
		b.salida(props...)
		b.ok()
	}
}

// Un agente que junta decisiones no puede tapar el aviso de que se frenó.
func TestMuchasDecisionesNoTapanUnProblema(t *testing.T) {
	b := nuevoBanco(t)
	muchasDecisiones(b, 150)
	b.g.Frenar("a", "mirando")
	if n := conPrefijo(b.causas(), "frenado:"); n != 1 {
		t.Fatalf("avisos de frenado: %d en %v", n, b.causas())
	}
}

func TestTopeDeAccionesQueEsperan(t *testing.T) {
	b := nuevoBanco(t)
	muchasDecisiones(b, 150)
	v, err := b.g.Ver("a")
	if err != nil || v.Esperan != 100 {
		t.Fatal(v.Esperan, err)
	}
	b.salida(etiquetar("999"), comentar("999", "x"))
	if r := b.ok(); r.Acciones[0].Codigo != "tope_pendientes" || r.Acciones[1].Estado != Simulada {
		t.Fatal(resumido(r.Acciones))
	}
}

// Con aviso-cmd roto o colgado, cada pasada intenta uno solo; al volver, salen todos.
func TestAvisoCmdRotoCuestaUnIntentoPorPasada(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.escribir("aviso-roto", "", 0o644)
	b.salida(etiquetar("1"), etiquetar("2"), etiquetar("3"))
	b.ok()
	if n := len(b.avisos()); n != 1 {
		t.Fatal("intentos en una pasada: ", n)
	}
	primero := b.avisos()[0].Causa
	b.g.avisarPendientes("a")
	if c := b.causas(); len(c) != 2 || c[1] == primero {
		t.Fatal("el que falló pasa al final: ", c)
	}
	os.Remove(filepath.Join(b.dir, "aviso-roto"))
	b.ahora = b.ahora.Add(time.Minute)
	b.g.avisarPendientes("a")
	if n := len(b.estado().PorAvisar); n != 0 {
		t.Fatal("quedaron sin salir: ", n)
	}
}

// Un tic que no avanza deja de marcarse: el vigía del nodo tiene que notarlo.
func TestTicTrabadoDejaDeMarcarse(t *testing.T) {
	l, s := latidoCada, sinAvanceMax
	latidoCada, sinAvanceMax = 20*time.Millisecond, 200*time.Millisecond
	defer func() { latidoCada, sinAvanceMax = l, s }()
	b := nuevoBanco(t)
	b.alta()
	marca := filepath.Join(b.g.raiz(), ".nodo", "ultimo-tic")
	b.turno(`sleep 0.6; rm "` + marca + `"; sleep 0.3; [ -e "` + marca + `" ] || touch "$D/sin-marca"; echo '{"resumen":"x","acciones":[]}'`)
	b.tic()
	if !b.leerExiste("sin-marca") {
		t.Fatal("la marca se siguió renovando sin avance")
	}
}
