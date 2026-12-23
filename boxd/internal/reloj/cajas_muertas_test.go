package reloj

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// sensorForense es un Sensor que además contesta lo que docker inspect diría de la caja
// (una respuesta por consulta; la última se repite) y, si se le pide, memory.peak.
type sensorForense struct {
	sensorPico
	fins   []FinCaja
	nFin   int
	peak   int
	peakOK bool
}

func (s *sensorForense) Fin(context.Context, string) (FinCaja, bool) {
	f := s.fins[minInt(s.nFin, len(s.fins)-1)]
	s.nFin++
	return f, true
}

type sensorConPeak struct{ sensorForense }

func (s *sensorConPeak) MedirPico(context.Context, string) func() (int, bool) {
	return func() (int, bool) { return s.peak, s.peakOK }
}

var (
	corre   = FinCaja{Estado: "running"}
	muertaO = FinCaja{Estado: "exited", OOMKilled: true, Exit: 137}
)

func conRearranque(rob *Robustez, falla error) *int {
	n := 0
	rob.Rearrancar = func(context.Context, string) error { n++; return falla }
	return &n
}

const noCorre = "Error response from daemon: container 5b1c is not running"

// El caso de producción: bajo gVisor el OOM mata el contenedor, el cgroup desaparece
// (oom_kill no sube) y el gate solo muestra "is not running".
func TestOOMPorInspectRearrancaYReintentaConElDoble(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, noCorre}, {0, "ok"}}}
	mem := &memAnotada{}
	sen := &sensorForense{sensorPico: sensorPico{uso: 900, ooms: []int{0}}, fins: []FinCaja{corre, muertaO, corre}}
	rob := robustez(t, sen)
	arranques := conRearranque(rob, nil)
	inf, err := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, mem)
	if err != nil || inf.Gates[0].Exit != 0 || run.n != 2 || *arranques != 1 {
		t.Fatalf("%v %+v corridas=%d arranques=%d", err, inf, run.n, *arranques)
	}
	if len(mem.maxes) != 3 || mem.maxes[0] != 4096 || mem.maxes[1] != 8192 || mem.maxes[2] != 1200 {
		t.Fatalf("techos %v", mem.maxes)
	}
	w, _ := st.Load("123")
	if !hayEvento(w, "caja", "rearrancada") || !hayEvento(w, "reintento", CausaMemoria) || w.Fallo != nil {
		t.Fatalf("%+v %+v", w.Eventos, w.Fallo)
	}
	// picos.json: el techo con el que murió y el techo con el que pasó. La próxima pide eso.
	a := rob.Picos.Entrada(w, "test")
	if a.OOMMB != 4096 || a.TechoMB != 8192 || a.PicoMB != 900 {
		t.Fatalf("%+v", a)
	}
	if n := Necesidad(w, "test", 4096, 1200, rob.Picos); n != 8192 {
		t.Fatalf("la próxima corrida pide %d", n)
	}
}

func TestOOMSinLugarParaSubirNoReintentaYDicePorQue(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{137, "Killed"}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, muertaO}}
	rob := robustez(t, sen)
	rob.TopeMB = 4096 // el pedido ya es el tope: el doble no entra
	conRearranque(rob, nil)
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 1 || f == nil || f.Causa != CausaMemoria || !f.Escalado || f.Reintentos != 0 {
		t.Fatalf("corridas=%d %+v", run.n, f)
	}
	if !strings.HasPrefix(f.Diagnostico, "oom (gate test, limit 4096 MB): docker inspect: exited, exit 137, OOMKilled") ||
		!strings.Contains(f.Diagnostico, "Not retrying: it already ran with 4096 MB") || !strings.Contains(f.Diagnostico, "--budget-mb") {
		t.Fatal(f.Diagnostico)
	}
	if !strings.Contains(inf.Gates[0].Cola, "[boxd] oom (gate test, limit 4096 MB)") {
		t.Fatal(inf.Gates[0].Cola)
	}
	// Aunque no hubo reintento, el techo con el que murió queda: la próxima no arranca más abajo.
	if a := rob.Picos.Entrada(w, "test"); a.OOMMB != 4096 {
		t.Fatalf("%+v", a)
	}
}

// Una rama con una fuga muere con X y con 2X: en picos.json queda X, no 2X.
func TestElSegundoOOMNoSubeLoAprendido(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, noCorre}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, muertaO, corre, muertaO}}
	rob := robustez(t, sen)
	conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if a := rob.Picos.Entrada(w, "test"); run.n != 2 || a.OOMMB != 4096 || w.Fallo == nil || w.Fallo.Reintentos != 1 {
		t.Fatalf("corridas=%d %+v %+v", run.n, a, w.Fallo)
	}
}

func TestOOMSiLaCajaNoArrancaNoReintenta(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, noCorre}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, muertaO}}
	rob := robustez(t, sen)
	conRearranque(rob, errors.New("docker start: no"))
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if run.n != 1 || w.Fallo == nil || !strings.Contains(w.Fallo.Diagnostico, "could not be restarted") || !hayEvento(w, "caja", "no_arranca") {
		t.Fatalf("corridas=%d %+v", run.n, w.Fallo)
	}
}

func TestCajaMuertaSinOOMSeRearrancaYNoSeInventaCausa(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, noCorre}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, {Estado: "exited", Exit: 1}}}
	rob := robustez(t, sen)
	arranques := conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 1 || *arranques != 1 || f == nil || f.Causa != CausaDesconocida {
		t.Fatalf("corridas=%d arranques=%d %+v", run.n, *arranques, f)
	}
	if !strings.HasPrefix(f.Diagnostico, "The box died during the gate (docker inspect: exited, exit 1, without OOMKilled); boxd restarted it") {
		t.Fatal(f.Diagnostico)
	}
}

func TestCajaMuertaAntesDelGateSeLevanta(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{0, "ok"}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{muertaO}}
	rob := robustez(t, sen)
	arranques := conRearranque(rob, nil)
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	if run.n != 1 || *arranques != 1 || inf.Gates[0].Exit != 0 {
		t.Fatalf("corridas=%d arranques=%d %+v", run.n, *arranques, inf)
	}
}

func TestTimeoutNoSeReintenta(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{124, "x\n" + MarcaPlazo + "; " + MarcaSinConfirmar + ": siguen vivos procesos del grupo 77"}}}
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), &memAnotada{})
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 1 || f == nil || f.Causa != CausaTimeout || !f.Escalado || f.Reintentos != 0 {
		t.Fatalf("corridas=%d %+v", run.n, f)
	}
	if !strings.Contains(f.Diagnostico, "is not retried") || !strings.Contains(f.Diagnostico, "memory may still be held") {
		t.Fatal(f.Diagnostico)
	}
}

type memQueFalla struct{ n int }

func (m *memQueFalla) Aplicar(string, int, int) (bool, error) {
	m.n++
	return false, errors.New("docker update: no")
}

// vivo.go ignoraba el error al subir el techo y el gate corría con 1,2 GB.
func TestSiElTechoNoSubeElGateNoCorre(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{0, "ok"}}}
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), &memQueFalla{})
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 0 || inf.Gates[0].Exit == 0 || f == nil || f.Causa != CausaMemoria || !f.Escalado {
		t.Fatalf("corridas=%d %+v %+v", run.n, inf.Gates, f)
	}
	if !strings.HasPrefix(f.Diagnostico, "Gate test did not run: could not set the box memory limit to 4096 MB") {
		t.Fatal(f.Diagnostico)
	}
}

// Aplicar devuelve false también cuando sale bien (docker no escribe memory.high): eso
// no es un fracaso.
func TestElBoolDeAplicarNoFrenaElGate(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{0, "ok"}}}
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), &memAnotada{})
	if run.n != 1 || inf.Gates[0].Exit != 0 {
		t.Fatalf("corridas=%d %+v", run.n, inf.Gates)
	}
}

// La base roja no tapa un fallo del nodo: ese exit no dice nada del código.
func TestLaBaseNoTapaInfraestructura(t *testing.T) {
	casos := []struct {
		nombre string
		exit   int
		cola   string
		fins   []FinCaja
		causa  string
	}{
		{"timeout", 124, "x\n" + MarcaPlazo + " and was cut off", []FinCaja{corre}, CausaTimeout},
		{"oom", 1, noCorre, []FinCaja{corre, muertaO}, CausaMemoria},
		{"sin reporte", 1, "corriendo dotnet test\nsin reporte trx en TestResults", []FinCaja{corre}, CausaDesconocida},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			st, _ := preparar(t, cfgConMem)
			w, _ := st.Load("123")
			w.Baseline = map[string]int{"test": c.exit}
			st.Save(w)
			rob := robustez(t, &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: c.fins})
			rob.Reintentar = false
			conRearranque(rob, nil)
			run := &secuencia{rs: []resultado{{c.exit, c.cola}}}
			inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
			w, _ = st.Load("123")
			if w.Fallo == nil || w.Fallo.Causa != c.causa || inf.Gates[0].Preexisting {
				t.Fatalf("%+v %+v", w.Fallo, inf.Gates)
			}
			// Y publicar no sale verde por la base.
			rob = robustez(t, &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: c.fins})
			rob.Reintentar = false
			conRearranque(rob, nil)
			pub, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(),
				Runner: &secuencia{rs: []resultado{{c.exit, c.cola}}}, Sonda: SondaVacia{}, Mem: &memAnotada{}, Ahora: ahoraFijo, Robustez: rob})
			if err != nil || pub.Codigo != "gates_rojos" || pub.Gates[0].Preexisting {
				t.Fatalf("%v %+v", err, pub)
			}
		})
	}
}

func TestMemoryPeakGanaAlMuestreo(t *testing.T) {
	casos := []struct {
		nombre        string
		muestra, peak int
		peakOK        bool
		queda         int
	}{
		{"peak del gate", 1500, 3100, true, 3100},
		{"peak no vale (no subió durante el gate)", 1500, 0, false, 1500},
		// Un pico real entre dos muestras puede quedar pegado al techo: no se descarta.
		{"peak pegado al techo se conserva", 1500, 4000, true, 4000},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			st, _ := preparar(t, cfgConMem)
			sen := &sensorConPeak{sensorForense{sensorPico: sensorPico{uso: c.muestra, ooms: []int{0}}, fins: []FinCaja{corre}, peak: c.peak, peakOK: c.peakOK}}
			rob := robustez(t, sen)
			run := &secuencia{rs: []resultado{{0, "ok"}}}
			PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
			w, _ := st.Load("123")
			if a := rob.Picos.Entrada(w, "test"); a.PicoMB != c.queda || a.UltimoMB != c.queda || a.TechoMB != 4096 {
				t.Fatalf("%+v", a)
			}
		})
	}
}

func TestPicosFormatoViejoMaximoYTechos(t *testing.T) {
	p := Picos{Dir: t.TempDir()}
	// El archivo de producción: un número por gate.
	os.WriteFile(filepath.Join(p.Dir, "picos.json"), []byte(`{"api|test": 1415, "api|lint": 300}`), 0o644)
	w := WI{ID: "1", Tracker: Tracker{Repo: "api"}}
	if a := p.Entrada(w, "test"); a.PicoMB != 1415 {
		t.Fatalf("%+v", a)
	}
	// Una corrida verde con pico más bajo no baja el máximo; guarda aparte el de la corrida y el techo.
	if err := p.AnotarVerde(w, "test", 1000, 2048); err != nil {
		t.Fatal(err)
	}
	a := p.Entrada(w, "test")
	if a.PicoMB != 1415 || a.UltimoMB != 1000 || a.TechoMB != 2048 {
		t.Fatalf("%+v", a)
	}
	// Escribir una entrada no pierde las otras del formato viejo.
	if b := p.Entrada(w, "lint"); b.PicoMB != 300 {
		t.Fatalf("lint %+v", b)
	}
	// 1415 * 1,3 = 1839 -> 2048.
	if n := Necesidad(w, "test", 5120, 1200, p); n != 2048 {
		t.Fatal(n)
	}
	// Un pico inflado no hace pedir más que el techo con el que ya pasó.
	p.AnotarVerde(w, "test", 2040, 2048)
	if n := Necesidad(w, "test", 5120, 1200, p); n != 2048 {
		t.Fatal("el pedido creció por encima del techo con el que pasó:", n)
	}
	// Murió con 2048: la próxima pide el doble aunque el pico diga otra cosa.
	p.AnotarOOM(w, "test", 2048)
	if n := Necesidad(w, "test", 5120, 1200, p); n != 4096 {
		t.Fatal(n)
	}
	// Pasó con 4096: ese techo queda de piso.
	p.AnotarVerde(w, "test", 1200, 4096)
	if n := Necesidad(w, "test", 5120, 1200, p); n != 4096 {
		t.Fatal(n)
	}
}

func TestClasificadorSinMarcasSueltas(t *testing.T) {
	casos := []struct {
		nombre string
		exit   int
		salida string
		causa  string
	}{
		{"una URL del registro no es red", 1, "npm http fetch GET 200 https://registry.npmjs.org/left-pad\nalgo salió mal", CausaDesconocida},
		{"request to https no es red", 1, "request to https://api.interna/x devolvió 500", CausaDesconocida},
		{"failed to download no es red", 1, "failed to download the fixture", CausaDesconocida},
		{"killed process suelto no es memoria", 1, "cleanup: killed process tree of the dev server", CausaDesconocida},
		{"memory limit suelto no es memoria", 1, "warning: memory limit is 512", CausaDesconocida},
		{"allocation failed suelto no es memoria", 1, "port allocation failed", CausaDesconocida},
		{"el kernel sí", 1, "Out of memory: Killed process 4242 (node)", CausaMemoria},
		{"gvisor sí", 1, "gvisor_sentry invoked oom-killer", CausaMemoria},
		{"errno de red sí", 1, "FetchError: request to https://registry.npmjs.org/x failed, reason: connect ETIMEDOUT 1.2.3.4:443", CausaRed},
		{"nuget sí", 1, "error NU1301: Unable to load the service index for source https://api.nuget.org/v3/index.json", CausaRed},
		{"el plazo gana al texto", 124, "JavaScript heap out of memory\n" + MarcaPlazo + " and was cut off", CausaTimeout},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			if causa, _ := ClasificarGate(c.exit, c.salida, false); causa != c.causa {
				t.Fatalf("causa %q, quería %q", causa, c.causa)
			}
		})
	}
	// La evidencia de afuera gana a cualquier texto.
	if causa, _ := ClasificarGate(1, "  ● Pedido › falla\nTests: 1 failed", true); causa != CausaMemoria {
		t.Fatal(causa)
	}
}

func TestDiagnosticoDesconocidaDiceLoQueLaSalidaDice(t *testing.T) {
	pw := "Running 12 tests using 4 workers\n  12 passed (1.4m)\nglobalTeardown: se cayó"
	d := Diagnosticar(Fallo{Gate: "e2e", Causa: CausaDesconocida, Exit: 1, Salida: pw}, 0)
	if !strings.Contains(d, "The output says 12 passed and no failing test") {
		t.Fatal(d)
	}
	dn := "Passed!  - Failed:     0, Passed:   120, Skipped: 0\nsin reporte trx en TestResults/"
	d = Diagnosticar(Fallo{Gate: "test", Causa: CausaDesconocida, Exit: 2, Salida: dn}, 0)
	if !strings.Contains(d, "120 passed") || !strings.Contains(d, "the test report is missing") || !strings.Contains(d, "sin reporte trx") {
		t.Fatal(d)
	}
	// Con tests rojos no se dice que pasaron.
	d = Diagnosticar(Fallo{Gate: "e2e", Causa: CausaDesconocida, Exit: 1, Salida: "  11 passed\n  1 failed"}, 0)
	if strings.Contains(d, "no failing test") {
		t.Fatal(d)
	}
	d = Diagnosticar(Fallo{Gate: "x", Causa: CausaDesconocida, Exit: 3, Salida: "paso 1\nfatal: no such file or directory: reporte\nlimpiando\nchau"}, 0)
	if !strings.Contains(d, "First line with an error: fatal: no such file") {
		t.Fatal(d)
	}
}

func TestColaCircularGuardaSoloElFinal(t *testing.T) {
	c := nuevaCola()
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(c, "línea %d con ñ\n", i)
	}
	s := c.String()
	if len(s) > colaRunner || len(c.buf) > colaRunner || !strings.HasSuffix(s, "línea 4999 con ñ\n") || strings.Contains(s, "línea 0 ") {
		t.Fatalf("%d bytes", len(s))
	}
	if strings.ContainsRune(s, '�') {
		t.Fatal("cortó un carácter por la mitad")
	}
	// Una sola escritura más grande que el buffer.
	c = nuevaCola()
	c.Write([]byte(strings.Repeat("a", colaRunner*3) + "fin"))
	if s := c.String(); len(s) != colaRunner || !strings.HasSuffix(s, "fin") {
		t.Fatal(len(s))
	}
}

func TestBashNoAcumulaLaSalida(t *testing.T) {
	exit, cola, err := Bash{}.Run(context.Background(), t.TempDir(), "x", "head -c 300000 /dev/zero | tr '\\0' 'a'; echo; echo fin; exit 3")
	if err != nil || exit != 3 || len(cola) > colaRunner || !strings.HasSuffix(cola, "fin\n") {
		t.Fatalf("%v exit=%d bytes=%d", err, exit, len(cola))
	}
}

// dockerDeMentira escribe un "docker" que corre en el host lo que se le pide por exec, contesta
// inspect con lo que diga el archivo `inspect` y anota cada llamada en `log`.
func dockerDeMentira(t *testing.T, inspect string) (Docker, string) {
	t.Helper()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "inspect"), []byte(inspect+"\n"), 0o644)
	guion := `#!/bin/bash
d="` + dir + `"
echo "$*" | head -1 >> "$d/log"
case "$1" in
  inspect) cat "$d/inspect"; exit 0 ;;
  events) cat "$d/events" 2>/dev/null; exit 0 ;;
  exec) ;;
  *) exit 0 ;;
esac
shift
while :; do
  case "$1" in
    -w) cd "$2" || exit 97; shift 2 ;;
    -u) shift 2 ;;
    *) break ;;
  esac
done
shift
exec "$@"
`
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(guion), 0o755); err != nil {
		t.Fatal(err)
	}
	return Docker{Bin: bin}, dir
}

func muerto(pid int) bool {
	for i := 0; i < 50; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// B5: al vencer el plazo se mata el grupo de procesos del gate adentro de la caja (no el
// bash solo) y se confirma. El "docker" es falso: el guion corre en el host.
func TestPlazoVencidoMataElGrupoDelGateYConfirma(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // bash -l sin el perfil de quien corre los tests
	dk, dir := dockerDeMentira(t, "running false 0")
	wt := t.TempDir()
	hijo := filepath.Join(wt, "hijo.pid")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := "sleep 300 & echo $! > " + hijo + "; echo arrancó; sleep 300"
	exit, cola, err := EnCaja{Docker: dk, ID: "9", Usuario: "agent"}.Run(ctx, wt, "test", cmd)
	if err != nil || exit != 124 {
		t.Fatalf("%v exit=%d %s", err, exit, cola)
	}
	if !strings.Contains(cola, "arrancó") || !strings.Contains(cola, MarcaPlazo+": its process group was killed and it was confirmed to have ended") {
		t.Fatal(cola)
	}
	b, err := os.ReadFile(hijo)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	fmt.Sscan(string(b), &pid)
	if pid <= 1 || !muerto(pid) {
		t.Fatalf("el nieto %d sigue vivo", pid)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log"))
	if !strings.Contains(string(log), "exec -u root box-9 bash -c") {
		t.Fatalf("no se mató como root:\n%s", log)
	}
	if strings.Contains(string(log), "pkill") {
		t.Fatal("volvió el pkill por texto")
	}
}

func TestGateEnCajaDevuelveSuExitYSuSalida(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dk, _ := dockerDeMentira(t, "running false 0")
	exit, cola, err := EnCaja{Docker: dk, ID: "9"}.Run(context.Background(), t.TempDir(), "test", "echo hola; exit 7")
	if err != nil || exit != 7 || !strings.Contains(cola, "hola") {
		t.Fatalf("%v exit=%d %q", err, exit, cola)
	}
}

func TestAplicarConfirmaElTechoConInspect(t *testing.T) {
	// 4096 MB en bytes: el techo quedó.
	dk, dir := dockerDeMentira(t, "4294967296")
	if alto, err := dk.Aplicar("9", 4096, 0); err != nil || alto {
		t.Fatalf("un techo que quedó no es error (y el bool es siempre falso): %v %v", alto, err)
	}
	// docker volvió sin error pero el techo es otro.
	os.WriteFile(filepath.Join(dir, "inspect"), []byte("1258291200\n"), 0o644)
	_, err := dk.Aplicar("9", 4096, 0)
	if err == nil || !strings.Contains(err.Error(), "docker inspect says 1200 MB") {
		t.Fatal(err)
	}
}

func TestFinDeLaCajaPorInspect(t *testing.T) {
	dk, _ := dockerDeMentira(t, "exited true 137")
	f, ok := dk.Fin(context.Background(), "9")
	if !ok || f.Corre() || !f.OOM() {
		t.Fatalf("%+v %v", f, ok)
	}
	// Exit 137 sin la marca también cuenta; un contenedor que corre, nunca.
	if !(FinCaja{Estado: "exited", Exit: 137}).OOM() || (FinCaja{Estado: "running", OOMKilled: true}).OOM() || (FinCaja{Estado: "exited", Exit: 1}).OOM() {
		t.Fatal("OOM mal leído")
	}
	if _, ok := LeerFin("cualquier cosa"); ok {
		t.Fatal("una salida rara no es un estado")
	}
}

func escribirPeak(t *testing.T, dir string, mb int, modo os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, "memory.peak")
	os.Chmod(p, 0o644)
	if err := os.WriteFile(p, []byte(fmt.Sprintf("%d\n", mb*1024*1024)), 0o644); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, modo)
}

func TestMedirPicoNuncaUsaElAcumuladoCrudo(t *testing.T) {
	viejaRaiz := RaizCgroup
	defer func() { RaizCgroup = viejaRaiz }()
	RaizCgroup = t.TempDir()
	dk, dir := dockerDeMentira(t, "abc123")
	cg := filepath.Join(RaizCgroup, "docker", "abc123")
	os.MkdirAll(cg, 0o755)
	os.WriteFile(filepath.Join(cg, "memory.current"), []byte("1\n"), 0o644)
	_ = dir
	ctx := context.Background()

	// Kernel sin reinicio (el archivo no se deja escribir): un gate anterior dejó 5000.
	escribirPeak(t, cg, 5000, 0o444)
	if os.Geteuid() != 0 {
		leer := dk.MedirPico(ctx, "peak-a")
		if leer == nil {
			t.Fatal("hay memory.peak")
		}
		if mb, ok := leer(); ok {
			t.Fatalf("el pico no subió durante el gate: %d no es de este gate", mb)
		}
		leer = dk.MedirPico(ctx, "peak-a")
		escribirPeak(t, cg, 6200, 0o444)
		if mb, ok := leer(); !ok || mb != 6200 {
			t.Fatalf("subió durante el gate: %d %v", mb, ok)
		}
	}

	// Kernel con reinicio (se deja escribir): vale aunque quede por debajo del acumulado viejo.
	escribirPeak(t, cg, 6200, 0o644)
	leer := dk.MedirPico(ctx, "peak-a")
	escribirPeak(t, cg, 3000, 0o644)
	if mb, ok := leer(); !ok || mb != 3000 {
		t.Fatalf("reiniciado: %d %v", mb, ok)
	}

	// Sin memory.peak no hay medidor: queda el muestreo.
	os.Remove(filepath.Join(cg, "memory.peak"))
	if dk.MedirPico(ctx, "peak-a") != nil {
		t.Fatal("sin archivo no hay lectura")
	}
}
