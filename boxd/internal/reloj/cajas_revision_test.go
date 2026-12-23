package reloj

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// 2: docker exec falla antes de que docker anote la muerte: el primer inspect dice running.
func TestElInspectSeRepiteSiLaCajaPareceCaida(t *testing.T) {
	esperasCortas(t)
	PlazoForense = 3 * time.Second
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, noCorre}, {0, "ok"}}}
	// antes del gate: corre. Después: corre, corre, y recién al tercero docker lo anota.
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, corre, corre, muertaO, corre}}
	rob := robustez(t, sen)
	arranques := conRearranque(rob, nil)
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if run.n != 2 || *arranques != 1 || inf.Gates[0].Exit != 0 || !hayEvento(w, "reintento", CausaMemoria) {
		t.Fatalf("corridas=%d arranques=%d %+v", run.n, *arranques, w.Eventos)
	}
}

type memNoBaja struct {
	maxes []int
}

func (m *memNoBaja) Aplicar(_ string, maxMB, _ int) (bool, error) {
	if n := len(m.maxes); n > 0 && maxMB < m.maxes[n-1] {
		return false, errors.New("no baja")
	}
	m.maxes = append(m.maxes, maxMB)
	return false, nil
}

// 3: si no se puede bajar de 8192 a 2048, el gate no corre con 8192 reservando 2048.
func TestSiElTechoNoBajaElGateSiguienteNoCorre(t *testing.T) {
	cfg := `{"gates": [{"name": "e2e", "cmd": "a", "hard": true, "memMb": 8192}, {"name": "lint", "cmd": "b", "hard": true, "memMb": 2048}],
	  "prTarget": "main", "tracker": {"provider": "ninguno", "repo": "api"}}`
	st, _ := preparar(t, cfg)
	run := &cuenta{}
	inf, err := Publicar(context.Background(), st, "123", Opciones{Aplicar: true, Perfil: PerfilPorDefecto(), Runner: run,
		Sonda: SondaVacia{}, Mem: &memNoBaja{}, Ahora: ahoraFijo, Robustez: robustez(t, &sensorPico{ooms: []int{0}})})
	if err != nil || run.n != 1 || len(inf.Gates) != 2 || inf.Gates[1].Exit == 0 {
		t.Fatalf("%v corridas=%d %+v", err, run.n, inf.Gates)
	}
	w, _ := st.Load("123")
	if w.Fallo == nil || w.Fallo.Gate != "lint" || !strings.Contains(w.Fallo.Diagnostico, "could not set the box memory limit to 2048 MB") {
		t.Fatalf("%+v", w.Fallo)
	}
}

// 4: el segundo paso recibe en_curso y no le baja la memoria al gate que corre.
func TestPasoEnCursoNoTocaElTecho(t *testing.T) {
	st, _ := preparar(t, cfgConMem)
	soltar, _, _ := st.Trabar("123", false)
	mem := &memAnotada{}
	run := &secuencia{rs: []resultado{{0, "ok"}}}
	inf, err := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), mem)
	if err != nil || inf.Codigo != "en_curso" || run.n != 0 || len(mem.maxes) != 0 {
		t.Fatalf("%v %+v corridas=%d techos=%v", err, inf, run.n, mem.maxes)
	}
	// 9: con la traba ajena ni siquiera se mira el estado para elegir el gate.
	if inf, err := PasoCon(context.Background(), st, "123", "no-existe", run, nil, ahoraFijo(), nil, nil); err != nil || inf.Codigo != "en_curso" {
		t.Fatalf("%v %+v", err, inf)
	}
	soltar()
	// El paso que sí corre deja la caja en el techo de edición, él mismo.
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0}}), mem)
	if n := len(mem.maxes); n != 2 || mem.maxes[0] != 4096 || mem.maxes[1] != 1200 {
		t.Fatalf("techos %v", mem.maxes)
	}
}

// 5: si ps falla adentro de la caja, "no vi ninguno" no es "terminaron".
func TestSiPsFallaNoSeConfirmaLaMuerte(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	falsos := t.TempDir()
	os.WriteFile(filepath.Join(falsos, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	t.Setenv("PATH", falsos+string(os.PathListSeparator)+os.Getenv("PATH"))
	dk, _ := dockerDeMentira(t, "running false 0")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	exit, cola, err := EnCaja{Docker: dk, ID: "9"}.Run(ctx, t.TempDir(), "test", "sleep 300")
	if err != nil || exit != 124 || !strings.Contains(cola, MarcaSinConfirmar) || !strings.Contains(cola, "ps failed") {
		t.Fatalf("%v exit=%d %s", err, exit, cola)
	}
	if strings.Contains(cola, "confirmed to have ended") {
		t.Fatal(cola)
	}
}

// 10: lo que boxd asigna no crece con la salida del gate. Con CombinedOutput, 48 MB de
// salida son al menos 48 MB asignados.
func TestLaMemoriaNoCreceConLaSalidaDelGate(t *testing.T) {
	asignado := func(megas string) uint64 {
		var a, b runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&a)
		exit, cola, err := Bash{}.Run(context.Background(), t.TempDir(), "x", "head -c "+megas+"000000 /dev/zero | tr '\\0' 'a'; echo fin")
		runtime.ReadMemStats(&b)
		if err != nil || exit != 0 || len(cola) > colaRunner || !strings.HasSuffix(cola, "fin\n") {
			t.Fatalf("%v exit=%d bytes=%d", err, exit, len(cola))
		}
		return b.TotalAlloc - a.TotalAlloc
	}
	chico, grande := asignado("1"), asignado("48")
	if grande > 4<<20 {
		t.Fatalf("48 MB de salida costaron %d KB asignados (1 MB costó %d KB)", grande>>10, chico>>10)
	}
}

// sensorConEventos suma a sensorForense lo que docker events diría del contenedor.
type sensorConEventos struct {
	sensorForense
	ev      EventosCaja
	pedidos int
}

func (s *sensorConEventos) Eventos(_ context.Context, _ string, desde, hasta time.Time) (EventosCaja, bool) {
	s.pedidos++
	if !desde.Before(hasta) {
		return EventosCaja{}, false
	}
	return s.ev, true
}

func esperasCortas(t *testing.T) {
	t.Helper()
	viejas, viejo := esperasSondeo, PlazoForense
	t.Cleanup(func() { esperasSondeo, PlazoForense = viejas, viejo })
	esperasSondeo = []time.Duration{time.Millisecond, time.Millisecond}
}

// A: un exit 1 con una salida cualquiera y un inspect que dice running. Lo único que
// delata el OOM son los eventos de docker de la ventana del gate.
func TestElOOMSeVePorEventosAunqueElExitNoDigaNada(t *testing.T) {
	esperasCortas(t)
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, "se cortó la conexión con el runner"}, {0, "ok"}}}
	sen := &sensorConEventos{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}},
		ev: EventosCaja{Murio: true, Exit: 137}}
	rob := robustez(t, sen)
	arranques := conRearranque(rob, nil)
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if run.n != 2 || inf.Gates[0].Exit != 0 || *arranques != 1 || !hayEvento(w, "reintento", CausaMemoria) || sen.pedidos != 1 {
		t.Fatalf("corridas=%d arranques=%d eventos=%d %+v", run.n, *arranques, sen.pedidos, w.Eventos)
	}
	// Un evento oom con la caja viva (runc mata un proceso, no el contenedor): memoria, sin rearranque.
	st, _ = preparar(t, cfgConMem)
	sen = &sensorConEventos{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}}, ev: EventosCaja{OOM: true}}
	rob = robustez(t, sen)
	rob.Reintentar = false
	arranques = conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "Tests: 1 failed"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ = st.Load("123")
	if w.Fallo == nil || w.Fallo.Causa != CausaMemoria || *arranques != 0 || !strings.HasPrefix(w.Fallo.Diagnostico, "oom (gate test, limit 4096 MB)") {
		t.Fatalf("arranques=%d %+v", *arranques, w.Fallo)
	}
	// La caja murió sin OOM y el inspect nunca lo mostró: igual se sabe y se dice de dónde.
	st, _ = preparar(t, cfgConMem)
	sen = &sensorConEventos{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}}, ev: EventosCaja{Murio: true, Exit: 2}}
	rob = robustez(t, sen)
	conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "x"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ = st.Load("123")
	if w.Fallo == nil || w.Fallo.Causa != CausaDesconocida || !strings.HasPrefix(w.Fallo.Diagnostico, "The box died during the gate (docker events: exited, exit 2, without OOMKilled)") {
		t.Fatalf("%+v", w.Fallo)
	}
}

func TestLeerEventosYComandoDeDocker(t *testing.T) {
	inicio := time.Unix(1765700000, 500)
	ev := LeerEventos(`{"status":"oom","Type":"container","Action":"oom","timeNano":1765700000000000900,"Actor":{"ID":"abc","Attributes":{"name":"box-9"}}}
ruido que no es json
{"Type":"container","Action":"die","time":1765700001,"timeNano":1765700001000000000,"Actor":{"ID":"abc","Attributes":{"exitCode":"137","name":"box-9"}}}`, inicio)
	if !ev.OOM || !ev.Murio || ev.Exit != 137 {
		t.Fatalf("%+v", ev)
	}
	if ev := LeerEventos("", inicio); ev.OOM || ev.Murio {
		t.Fatalf("%+v", ev)
	}
	dk, dir := dockerDeMentira(t, "running false 0")
	hasta := time.Now()
	os.WriteFile(filepath.Join(dir, "events"), []byte(fmt.Sprintf(`{"status":"die","timeNano":%d,"Actor":{"Attributes":{"exitCode":"1"}}}`+"\n", hasta.Add(-time.Second).UnixNano())), 0o644)
	ev, ok := dk.Eventos(context.Background(), "9", hasta.Add(-time.Minute), hasta)
	if !ok || !ev.Murio || ev.Exit != 1 || ev.OOM {
		t.Fatalf("%+v %v", ev, ok)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log"))
	for _, parte := range []string{"events --since ", " --until ", "--filter container=box-9", "--filter event=oom", "--filter event=die"} {
		if !strings.Contains(string(log), parte) {
			t.Fatalf("falta %q en: %s", parte, log)
		}
	}
}

// sensorColgado: docker no contesta ni el inspect ni los eventos hasta que se le acaba el contexto.
type sensorColgado struct {
	sensorPico
	antes bool
}

func (s *sensorColgado) Fin(ctx context.Context, _ string) (FinCaja, bool) {
	if !s.antes { // el chequeo de antes del gate contesta
		s.antes = true
		return corre, true
	}
	<-ctx.Done()
	return FinCaja{}, false
}

func (s *sensorColgado) Eventos(ctx context.Context, _ string, _, _ time.Time) (EventosCaja, bool) {
	<-ctx.Done()
	return EventosCaja{}, false
}

// B: con docker colgado, todo el sondeo de después del gate tiene un plazo total.
func TestElSondeoForenseTienePlazoTotal(t *testing.T) {
	esperasCortas(t)
	PlazoForense = 150 * time.Millisecond
	st, _ := preparar(t, cfgConMem)
	rob := robustez(t, &sensorColgado{sensorPico: sensorPico{ooms: []int{0}}})
	rob.Reintentar = false
	hecho := make(chan struct{})
	t0 := time.Now()
	go func() {
		PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, noCorre}}}, nil, ahoraFijo(), rob, &memAnotada{})
		close(hecho)
	}()
	select {
	case <-hecho:
	case <-time.After(5 * time.Second):
		t.Fatal("el sondeo no respetó su plazo total")
	}
	if d := time.Since(t0); d > 2*time.Second {
		t.Fatalf("tardó %s", d)
	}
}

// esperaElPlazo es un runner que no vuelve hasta que boxd le vence el plazo.
type esperaElPlazo struct{ n int }

func (e *esperaElPlazo) Run(ctx context.Context, _, _, _ string) (int, string, error) {
	e.n++
	<-ctx.Done()
	return 124, "x\n" + MarcaPlazo + ": its process group was killed and it was confirmed to have ended", nil
}

const cfgPlazoCorto = `{
  "gates": [{"name": "test", "cmd": "jest", "hard": true, "timeoutSec": 1}],
  "prTarget": "main",
  "tracker": {"provider": "ninguno", "repo": "api"}
}`

// C: el plazo lo confirma boxd por su reloj. Con OOM además, gana el plazo y no se reintenta.
func TestPlazoVencidoDeVerdadConOOMNoSeReintenta(t *testing.T) {
	st, _ := preparar(t, cfgPlazoCorto)
	run := &esperaElPlazo{}
	PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), robustez(t, &sensorPico{ooms: []int{0, 1}}), &memAnotada{})
	w, _ := st.Load("123")
	f := w.Fallo
	if run.n != 1 || f == nil || f.Causa != CausaTimeout || f.Reintentos != 0 || !f.Escalado {
		t.Fatalf("corridas=%d %+v", run.n, f)
	}
	if !strings.HasPrefix(f.Diagnostico, "oom (gate test, limit 4096 MB)") || !strings.Contains(f.Diagnostico, "It also exceeded its time limit: not retrying") {
		t.Fatal(f.Diagnostico)
	}
}

// C: un gate que imprime la marca de plazo (o sale con 124) no tapa un OOM confirmado.
func TestLaMarcaDePlazoEnLaSalidaNoTapaUnOOM(t *testing.T) {
	for _, exit := range []int{1, 124} {
		if causa, _ := ClasificarGate(exit, "x\n"+MarcaPlazo+" and was cut off", true); causa != CausaMemoria {
			t.Fatalf("exit %d: %s", exit, causa)
		}
	}
	st, _ := preparar(t, cfgConMem)
	run := &secuencia{rs: []resultado{{1, "echo de un test: " + MarcaPlazo + " and was cut off"}, {0, "ok"}}}
	sen := &sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre, muertaO, corre}}
	rob := robustez(t, sen)
	conRearranque(rob, nil)
	inf, _ := PasoCon(context.Background(), st, "123", "test", run, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if run.n != 2 || inf.Gates[0].Exit != 0 || !hayEvento(w, "reintento", CausaMemoria) {
		t.Fatalf("corridas=%d %+v", run.n, w.Eventos)
	}
}

// Para todo el paquete: un gate rojo sondea a docker hasta agotar el plazo forense, y los
// tests con un Sensor que contesta inspect no pueden pagar 5 s cada uno.
func init() {
	PlazoForense = 40 * time.Millisecond
	esperasSondeo = []time.Duration{time.Millisecond, 2 * time.Millisecond, 5 * time.Millisecond}
}

// sensorEventoTardio publica el die recién en la consulta número `en`.
type sensorEventoTardio struct {
	sensorForense
	en, pedidos int
	desdes      []time.Time
}

func (s *sensorEventoTardio) Eventos(_ context.Context, _ string, desde, _ time.Time) (EventosCaja, bool) {
	s.pedidos++
	s.desdes = append(s.desdes, desde)
	if s.pedidos >= s.en {
		return EventosCaja{Murio: true, Exit: 137}, true
	}
	return EventosCaja{}, true
}

// 1: docker publica el die después de la primera consulta. Se sigue preguntando.
func TestElEventoQueLlegaTardeNoSeEscapa(t *testing.T) {
	esperasCortas(t)
	PlazoForense = 3 * time.Second
	st, _ := preparar(t, cfgConMem)
	sen := &sensorEventoTardio{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}}, en: 3}
	rob := robustez(t, sen)
	rob.Reintentar = false
	conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "Tests: 1 failed"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ := st.Load("123")
	if sen.pedidos != 3 || w.Fallo == nil || w.Fallo.Causa != CausaMemoria || !strings.HasPrefix(w.Fallo.Diagnostico, "oom (gate test, limit 4096 MB): docker events:") {
		t.Fatalf("consultas=%d %+v", sen.pedidos, w.Fallo)
	}
	// Sin evento ni muerte, el sondeo termina solo al agotar su plazo (y no antes).
	PlazoForense = 60 * time.Millisecond
	st, _ = preparar(t, cfgConMem)
	sen = &sensorEventoTardio{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}}, en: 1 << 30}
	rob = robustez(t, sen)
	t0 := time.Now()
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "Tests: 1 failed"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	w, _ = st.Load("123")
	if d := time.Since(t0); sen.pedidos < 3 || d < 60*time.Millisecond || d > 2*time.Second || w.Fallo == nil || w.Fallo.Causa != CausaCodigo {
		t.Fatalf("consultas=%d en %s %+v", sen.pedidos, d, w.Fallo)
	}
}

// 2: el OOM del primer intento no se le cuelga al reintento.
func TestElOOMDelIntentoAnteriorNoContaminaAlSiguiente(t *testing.T) {
	primero := time.Now()
	oomViejo := fmt.Sprintf(`{"Action":"oom","timeNano":%d}`+"\n"+`{"Action":"die","timeNano":%d,"Actor":{"Attributes":{"exitCode":"137"}}}`+"\n",
		primero.Add(50*time.Millisecond).UnixNano(), primero.Add(60*time.Millisecond).UnixNano())
	segundo := primero.Add(200 * time.Millisecond)
	// docker devuelve, por redondeo de --since, también lo del intento anterior.
	if ev := LeerEventos(oomViejo, segundo); ev.OOM || ev.Murio {
		t.Fatalf("el segundo intento heredó el OOM del primero: %+v", ev)
	}
	if ev := LeerEventos(oomViejo, primero); !ev.OOM || !ev.Murio {
		t.Fatalf("el primero sí lo tuvo: %+v", ev)
	}
	// Mismo segundo de reloj, nanosegundo anterior: tampoco.
	justo := time.Unix(1765700000, 900)
	if ev := LeerEventos(`{"Action":"oom","time":1765700000,"timeNano":1765700000000000900}`, justo); ev.OOM {
		t.Fatal("un evento del instante de inicio no es posterior")
	}
	// Y docker.Eventos lo aplica con lo que devuelve el daemon.
	dk, dir := dockerDeMentira(t, "running false 0")
	os.WriteFile(filepath.Join(dir, "events"), []byte(oomViejo), 0o644)
	if ev, ok := dk.Eventos(context.Background(), "9", segundo, segundo.Add(time.Second)); !ok || ev.OOM || ev.Murio {
		t.Fatalf("%+v %v", ev, ok)
	}
	// vivo le pasa a cada intento su propio inicio.
	esperasCortas(t)
	st, _ := preparar(t, cfgConMem)
	sen := &sensorEventoTardio{sensorForense: sensorForense{sensorPico: sensorPico{ooms: []int{0}}, fins: []FinCaja{corre}}, en: 1}
	rob := robustez(t, sen)
	conRearranque(rob, nil)
	PasoCon(context.Background(), st, "123", "test", &secuencia{rs: []resultado{{1, "x"}}}, nil, ahoraFijo(), rob, &memAnotada{})
	if len(sen.desdes) != 2 || !sen.desdes[1].After(sen.desdes[0]) {
		t.Fatalf("inicios %v", sen.desdes)
	}
}
