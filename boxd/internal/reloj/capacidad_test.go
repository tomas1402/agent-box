package reloj

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type sensorFijo map[string]int

func (s sensorFijo) UsoMB(_ context.Context, id string) (int, bool) { u, ok := s[id]; return u, ok }
func (s sensorFijo) OOMKills(context.Context, string) (int, bool)   { return 0, true }

// nodoDePrueba: 16 GB de total, disp lo que diga *disp, pids vivos los del mapa.
func nodoDePrueba(t *testing.T, disp *int, vivos map[int]bool) Nodo {
	t.Helper()
	reloj := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	return Nodo{
		Dir: t.TempDir(), MargenMB: 1024, Slots: 4, PesadoMB: 3072,
		Mem:    func() (int, int, error) { return 16000, *disp, nil },
		Vivo:   func(p int) bool { return vivos[p] },
		Ahora:  func() time.Time { reloj = reloj.Add(time.Second); return reloj },
		Sondeo: time.Millisecond, MaxEspera: time.Hour,
	}
}

func TestAlOchentaPorcientoNoEntraSuiteNueva(t *testing.T) {
	disp := 2000 // 16000 - 2000 = 87%
	n := nodoDePrueba(t, &disp, map[int]bool{1: true})
	n.Pid = 1
	n.MaxEspera = time.Second
	var vio string
	_, err := n.Admitir(context.Background(), "wi", "test", 100, func(c *EnCola) {
		if c != nil {
			vio = c.Motivo
		}
	})
	if err == nil || err.(*Error).Codigo != "cola_vencida" || !strings.Contains(vio, "ninguna suite nueva entra") {
		t.Fatal(err, vio)
	}
}

func TestLeerMeminfo(t *testing.T) {
	p := filepath.Join(t.TempDir(), "meminfo")
	os.WriteFile(p, []byte("MemTotal:       16321620 kB\nMemFree:  1 kB\nMemAvailable:    9925892 kB\n"), 0o644)
	tot, disp, err := LeerMeminfo(p)
	if err != nil || tot != 15939 || disp != 9693 {
		t.Fatal(tot, disp, err)
	}
}

func TestAdmitirPorMemoriaRealYCola(t *testing.T) {
	disp := 9000
	vivos := map[int]bool{1: true, 2: true}
	a := nodoDePrueba(t, &disp, vivos)
	a.Pid = 1
	soltarA, err := a.Admitir(context.Background(), "wi-a", "test", 5000, nil)
	if err != nil {
		t.Fatal(err)
	}
	// El gate A todavía no usa nada: sus 5000 MB cuentan como reservados.
	if f := a.Foto(context.Background()); f.ReservadoMB != 5000 || f.LibresMB != 9000-1024-5000 || f.GatesCorriendo != 1 {
		t.Fatalf("%+v", f)
	}
	b := a
	b.Pid = 2
	var avisos []EnCola
	b.Dormir = func(time.Duration) {
		// Mientras B espera, A termina y su memoria vuelve.
		if len(avisos) == 1 {
			soltarA()
		}
	}
	soltarB, err := b.Admitir(context.Background(), "wi-b", "test", 5000, func(c *EnCola) {
		if c != nil {
			avisos = append(avisos, *c)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer soltarB()
	if len(avisos) != 1 || avisos[0].Posicion != 1 || !strings.HasPrefix(avisos[0].Motivo, "memoria: pide 4,9 GB") {
		t.Fatalf("%+v", avisos)
	}
	if b.PosicionEnCola("wi-b") != nil {
		t.Fatal("ya admitido no sigue en la cola")
	}
}

func TestAdmitirUsaElUsoRealDeLosQueCorren(t *testing.T) {
	disp := 9000
	a := nodoDePrueba(t, &disp, map[int]bool{1: true, 2: true})
	a.Pid = 1
	if _, err := a.Admitir(context.Background(), "wi-a", "test", 5000, nil); err != nil {
		t.Fatal(err)
	}
	// A ya consume 4500 de sus 5000 (MemAvailable ya lo descuenta): solo 500 siguen reservados.
	disp = 4500 + 1024 + 500 + 3000
	b := a
	b.Pid, b.Sensor = 2, sensorFijo{"wi-a": 4500}
	b.Dormir = func(time.Duration) { t.Fatal("tenía que entrar sin esperar") }
	if _, err := b.Admitir(context.Background(), "wi-b", "lint", 3000, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAdmitirNoEntraYColaVencida(t *testing.T) {
	disp := 9000
	n := nodoDePrueba(t, &disp, map[int]bool{1: true})
	n.Pid = 1
	_, err := n.Admitir(context.Background(), "wi", "test", 15500, nil)
	if err == nil || err.(*Error).Codigo != "no_entra" {
		t.Fatal(err)
	}
	disp = 2000
	n.MaxEspera = 10 * time.Second
	_, err = n.Admitir(context.Background(), "wi", "test", 5000, nil)
	if err == nil || err.(*Error).Codigo != "cola_vencida" || !strings.Contains(err.Error(), "pide 4,9 GB") {
		t.Fatal(err)
	}
	if n.PosicionEnCola("wi") != nil {
		t.Fatal("el ticket vencido no queda en la cola")
	}
}

func TestPesadoEsperaSuTurnoYLivianoSeCuela(t *testing.T) {
	disp := 12000
	vivos := map[int]bool{7: true, 8: true, 9: true}
	n := nodoDePrueba(t, &disp, vivos)
	// Un pesado de otro proceso ya espera primero en la cola.
	primero := n
	primero.Pid = 7
	os.MkdirAll(filepath.Join(n.Dir, "cola"), 0o755)
	if _, err := primero.escribir("cola", "00000000000000000001__wi-x__7", ticket{WI: "wi-x", Gate: "test", NecesitaMB: 4000, Pid: 7}); err != nil {
		t.Fatal(err)
	}
	// Un liviano entra si deja lugar para el primero (12000-1024-1000 >= 4000).
	liv := n
	liv.Pid = 8
	liv.Dormir = func(time.Duration) { t.Fatal("el liviano tenía que colarse") }
	soltar, err := liv.Admitir(context.Background(), "wi-l", "lint", 1000, nil)
	if err != nil {
		t.Fatal(err)
	}
	soltar()
	// Un pesado espera detrás aunque entre: posición 2.
	pes := n
	pes.Pid = 9
	var pos []int
	pes.Dormir = func(time.Duration) { delete(vivos, 7) } // el primero se muere: su ticket se limpia
	soltar, err = pes.Admitir(context.Background(), "wi-p", "test", 4000, func(c *EnCola) {
		if c != nil {
			pos = append(pos, c.Posicion)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	soltar()
	if len(pos) != 1 || pos[0] != 2 {
		t.Fatalf("posiciones %v", pos)
	}
}

func TestTopeDeGatesPorCPU(t *testing.T) {
	disp := 15000
	vivos := map[int]bool{1: true, 2: true}
	n := nodoDePrueba(t, &disp, vivos)
	n.Slots = 1
	a := n
	a.Pid = 1
	soltarA, _ := a.Admitir(context.Background(), "a", "lint", 500, nil)
	b := n
	b.Pid = 2
	var motivo string
	b.Dormir = func(time.Duration) { soltarA() }
	soltarB, err := b.Admitir(context.Background(), "b", "lint", 500, func(c *EnCola) {
		if c != nil {
			motivo = c.Motivo
		}
	})
	if err != nil || !strings.HasPrefix(motivo, "cpu: 1 gates corriendo") {
		t.Fatal(err, motivo)
	}
	soltarB()
}

func TestSinMeminfoUsaElPresupuesto(t *testing.T) {
	n := Nodo{Dir: t.TempDir(), PresupuestoMB: 8000, Mem: func() (int, int, error) { return 0, 0, os.ErrNotExist }}
	f := n.Foto(context.Background())
	if f.Fuente != "presupuesto" || f.MemTotalMB != 8000 || f.LibresMB != 8000-1024 {
		t.Fatalf("%+v", f)
	}
}

func TestNecesidadAprendidaPorRepo(t *testing.T) {
	p := Picos{Dir: t.TempDir()}
	w := WI{ID: "1", Tracker: Tracker{Repo: "api"}, Gates: []Gate{{Nombre: "test"}, {Nombre: "build", MemMB: 3000}}}
	if n := Necesidad(w, "test", 5120, 1200, p); n != 5120 {
		t.Fatal(n)
	}
	if err := p.Anotar(w, "test", 2000); err != nil {
		t.Fatal(err)
	}
	// Otro WI del mismo repo hereda el pico: 2000 * 1,3 = 2600 -> 2816 (múltiplo de 256).
	otro := WI{ID: "2", Tracker: Tracker{Repo: "api"}}
	if n := Necesidad(otro, "test", 5120, 1200, p); n != 2816 {
		t.Fatal(n)
	}
	if n := Necesidad(w, "build", 5120, 1200, p); n != 3000 {
		t.Fatal(n)
	}
	if n := Necesidad(WI{Tracker: Tracker{Repo: "web"}}, "test", 5120, 1200, p); n != 5120 {
		t.Fatal("otro repo no hereda", n)
	}
	if _, err := os.Stat(filepath.Join(p.Dir, "picos.json")); err != nil {
		t.Fatal(err)
	}
}

func TestUnLectorSinLockNoBorraTickets(t *testing.T) {
	disp := 9000
	n := nodoDePrueba(t, &disp, map[int]bool{})
	os.MkdirAll(filepath.Join(n.Dir, "cola"), 0o755)
	medio := filepath.Join(n.Dir, "cola", "00000000000000000001__wi__5.json")
	os.WriteFile(medio, []byte(`{"wi":"wi","gat`), 0o644) // a medio escribir
	if n.PosicionEnCola("wi") != nil || n.Foto(context.Background()).Cola != 0 {
		t.Fatal("un ticket ilegible no cuenta")
	}
	if _, err := os.Stat(medio); err != nil {
		t.Fatal("el lector sin lock lo borró")
	}
}

func TestSinEsperaNoHaceColaNiPasaDelante(t *testing.T) {
	disp := 9000
	n := nodoDePrueba(t, &disp, map[int]bool{1: true})
	n.Pid = 1
	n.SinEspera = true
	n.Dormir = func(time.Duration) { t.Fatal("sin espera no duerme") }
	_, err := n.Admitir(context.Background(), "agente:a", "turno", 8500, nil)
	if err == nil || err.(*Error).Codigo != "sin_lugar" {
		t.Fatal(err)
	}
	if c := n.leer("cola"); len(c) != 0 {
		t.Fatalf("no se anota en la cola: %v", c)
	}
	// Con un gate en la cola no entra, aunque sobre lugar para los dos.
	if _, err := n.escribir("cola", "1__123__1", ticket{WI: "123", Gate: "test", NecesitaMB: 100, Pid: 1}); err != nil {
		t.Fatal(err)
	}
	_, err = n.Admitir(context.Background(), "agente:a", "turno", 100, nil)
	if err == nil || err.(*Error).Codigo != "sin_lugar" || !strings.Contains(err.Error(), "cola") {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(n.Dir, "cola"))
	soltar, err := n.Admitir(context.Background(), "agente:a", "turno", 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !n.Corriendo("agente:a") || n.Corriendo("a") {
		t.Fatal("el turno cuenta aparte de los work items")
	}
	soltar()
}

func TestUnTurnoDeAgenteNoOcupaLugarDeGates(t *testing.T) {
	disp := 9000
	n := nodoDePrueba(t, &disp, map[int]bool{1: true})
	n.Pid, n.Slots, n.MaxEspera = 1, 1, time.Second
	a := n
	a.SinEspera = true
	turno, err := a.Admitir(context.Background(), PrefijoAgente+"a", "turno", 3000, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer turno()
	if c := n.Foto(context.Background()); c.GatesCorriendo != 0 || c.ReservadoMB != 3000 {
		t.Fatalf("reserva memoria y no cuenta como gate: %+v", c)
	}
	gate, err := n.Admitir(context.Background(), "123", "test", 1000, nil)
	if err != nil {
		t.Fatal("el turno no puede dejar sin lugar a un gate: ", err)
	}
	// Con el lugar de gates tomado, un turno igual entra.
	otro, err := a.Admitir(context.Background(), PrefijoAgente+"b", "turno", 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	otro()
	gate()
}
