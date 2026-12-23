package agente

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// dockerFalso anota cada llamada en log, lleva en vivos los contenedores que "existen" y
// corre turno.sh como el comando del turno. Con el archivo inmortal, rm no borra.
const dockerFalso = `#!/bin/sh
D=$(dirname "$0")
echo "$*" >> "$D/log"
case "$1" in
ps) cat "$D/vivos" 2>/dev/null ;;
rm) if [ ! -e "$D/inmortal" ]; then grep -vxF -- "$4" "$D/vivos" > "$D/v2"; mv "$D/v2" "$D/vivos"; fi ;;
image)
  [ -e "$D/sin-imagen" ] && exit 1
  volumenes=$(cat "$D/volumenes" 2>/dev/null)
  if [ -n "$volumenes" ]; then config="{\"Volumes\":$volumenes}"; else config='{"Cmd":["sh"]}'; fi
  echo "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa $config" ;;
run)
  nombre=$5
  echo "$nombre" >> "$D/vivos"
  cat > "$D/entrada"
  . "$D/turno.sh"
  grep -vxF -- "$nombre" "$D/vivos" > "$D/v2"; mv "$D/v2" "$D/vivos" ;;
esac
exit 0
`

const avisoFalso = `#!/bin/sh
D=$(dirname "$0")
cat >> "$D/avisos"
[ ! -e "$D/aviso-roto" ]
`

type banco struct {
	t     *testing.T
	g     Gestor
	dir   string // del docker y el aviso falsos
	ahora time.Time
	disp  int
}

func nuevoBanco(t *testing.T) *banco {
	t.Helper()
	b := &banco{t: t, dir: t.TempDir(), ahora: time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC), disp: 12000}
	b.escribir("docker", dockerFalso, 0o755)
	b.escribir("aviso", avisoFalso, 0o755)
	b.salida()
	estado := t.TempDir()
	b.g = Gestor{
		Dir: estado, Docker: filepath.Join(b.dir, "docker"), AvisoCmd: filepath.Join(b.dir, "aviso"),
		Ahora:  func() time.Time { return b.ahora },
		Dormir: func(time.Duration) {},
		Nodo: reloj.Nodo{Dir: filepath.Join(estado, "capacidad"), Slots: 4, MargenMB: 1024,
			Mem: func() (int, int, error) { return 16000, b.disp, nil }},
	}
	return b
}

func (b *banco) escribir(nombre, texto string, modo os.FileMode) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.dir, nombre), []byte(texto), modo); err != nil {
		b.t.Fatal(err)
	}
}

func (b *banco) leer(nombre string) string {
	x, _ := os.ReadFile(filepath.Join(b.dir, nombre))
	return string(x)
}

// turno define qué hace el contenedor falso.
func (b *banco) turno(sh string) { b.escribir("turno.sh", sh, 0o644) }

// salida hace que el turno conteste estas acciones.
func (b *banco) salida(props ...Propuesta) {
	if props == nil {
		props = []Propuesta{}
	}
	j, _ := json.Marshal(map[string]any{"resumen": "listo", "acciones": props})
	b.escribir("salida", string(j), 0o644)
	b.turno(`cat "$D/salida"`)
}

func (b *banco) corridas() int { return strings.Count("\n"+b.leer("log"), "\nrun ") }

func (b *banco) avisos() []Aviso {
	b.t.Helper()
	var out []Aviso
	for _, l := range strings.Split(strings.TrimSpace(b.leer("avisos")), "\n") {
		if l == "" {
			continue
		}
		var a Aviso
		if err := json.Unmarshal([]byte(l), &a); err != nil {
			b.t.Fatal(err, l)
		}
		out = append(out, a)
	}
	return out
}

func (b *banco) mandato() Mandato {
	return Mandato{
		Proposito: "ordenar la bandeja", Duenio: "persona-a", CadenciaMin: 60,
		VenceEn: b.ahora.Add(30 * 24 * time.Hour).Format(time.RFC3339),
		Turno:   TurnoCfg{Imagen: "debian:bookworm-slim", Cmd: []string{"/bin/sh", "-c", "true"}, TimeoutSec: 60, MemMB: 64, CPUs: 0.5, Pids: 32, TmpMB: 8},
		Topes:   Topes{TurnosPorDia: 50, AccionesPorTurno: 5, AccionesPorDia: 20, FallosSeguidos: 5, EventosEnCola: 3, AvisosPorDia: 20, RechazosPorDia: 50},
		Acciones: []TipoAccion{
			{Tipo: "comentar", Modo: ModoAuto, PorDia: 10, Campos: []string{"ticket", "texto"}, Identidad: []string{"ticket"}},
			{Tipo: "etiquetar", Modo: ModoAprobar, PorDia: 10, Campos: []string{"ticket", "etiqueta"}, Identidad: []string{"ticket", "etiqueta"}},
		},
	}
}

func (b *banco) alta(cambios ...func(*Mandato)) {
	b.t.Helper()
	m := b.mandato()
	for _, f := range cambios {
		f(&m)
	}
	j, _ := json.Marshal(m)
	if _, _, err := b.g.Alta("a", j, true); err != nil {
		b.t.Fatal(err)
	}
}

func (b *banco) evento(clave string) {
	b.t.Helper()
	if _, err := b.g.Evento("a", clave, []byte(`{"n":"`+clave+`"}`)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *banco) correr() (*Resultado, error) { return b.g.Turno(context.Background(), "a") }

func (b *banco) ok() *Resultado {
	b.t.Helper()
	r, err := b.correr()
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

func (b *banco) estado() Estado {
	b.t.Helper()
	e, err := b.g.leerEstado("a")
	if err != nil {
		b.t.Fatal(err)
	}
	return e
}

func (b *banco) cola() []Evento {
	b.t.Helper()
	ids, err := b.g.pendientes("a")
	if err != nil {
		b.t.Fatal(err)
	}
	var out []Evento
	for _, seq := range ids {
		e, err := b.g.leerEvento("a", seq)
		if err != nil {
			b.t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

// auditado devuelve los "que" de la cadena, verificada.
func (b *banco) auditado() []string {
	b.t.Helper()
	_, es, err := b.g.Auditoria("a", 100000)
	if err != nil {
		b.t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Que)
	}
	return out
}

func cuantas(s []string, x string) (n int) {
	for _, v := range s {
		if v == x {
			n++
		}
	}
	return
}

// foto es el contenido de todos los archivos del agente menos las trabas.
func (b *banco) foto() map[string]string {
	out := map[string]string{}
	filepath.Walk(b.g.dir("a"), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() && !strings.HasSuffix(p, ".lock") {
			x, _ := os.ReadFile(p)
			out[p] = string(x)
		}
		return nil
	})
	return out
}

func codigo(err error) string {
	var e *reloj.Error
	if errors.As(err, &e) {
		return e.Codigo
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func comentar(ticket, texto string) Propuesta {
	return Propuesta{"comentar", map[string]string{"ticket": ticket, "texto": texto}}
}

func etiquetar(ticket string) Propuesta {
	return Propuesta{"etiquetar", map[string]string{"ticket": ticket, "etiqueta": "urgente"}}
}

func resumido(as []Accion) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.Estado+" "+a.Codigo)
	}
	return out
}

func TestArgsDelDockerRun(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.g.Runtime = "runsc"
	r := b.ok()
	quiere := "run --rm -i --name turno-a-1 --label agent-box.agente=a --network none --read-only" +
		" --tmpfs /tmp:rw,noexec,nosuid,size=8m --memory 64m --memory-swap 64m --cpus 0.5 --pids-limit 32" +
		" --cpu-shares 128 --cap-drop ALL --security-opt no-new-privileges --user 65534:65534 --log-driver none --pull never --runtime runsc" +
		" --no-healthcheck --entrypoint /bin/sh debian:bookworm-slim -c true"
	if got := strings.Join(ArgsTurno("a", 1, b.mandato().Turno, "runsc"), " "); got != quiere {
		t.Fatalf("\n%s\n%s", got, quiere)
	}
	// En la corrida real va el Id que se resolvió en el alta, no el nombre.
	if !strings.Contains(b.leer("log"), strings.Replace(quiere, "debian:bookworm-slim", "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", 1)+"\n") {
		t.Fatal(b.leer("log"))
	}
	for _, malo := range []string{"-v", "-e", "--mount", "--volume", "--env", "--env-file", "--privileged"} {
		if slices.Contains(ArgsTurno("a", 1, b.mandato().Turno, ""), malo) {
			t.Fatal("no puede llevar " + malo)
		}
	}
	var in map[string]any
	if err := json.Unmarshal([]byte(b.leer("entrada")), &in); err != nil {
		t.Fatal(err)
	}
	if in["agente"] != "a" || in["turno"] != 1.0 || in["proposito"] != "ordenar la bandeja" ||
		!reflect.DeepEqual(in["evento"], map[string]any{"clave": "e1", "datos": map[string]any{"n": "e1"}}) ||
		len(in["acciones"].([]any)) != 2 || in["ultimas"] == nil {
		t.Fatal(b.leer("entrada"))
	}
	if r.Evento != "e1" || r.Resumen != "listo" || len(b.cola()) != 0 {
		t.Fatalf("%+v: el evento sale cuando el turno termina bien", r)
	}
	if q := b.auditado(); !slices.Equal(q, []string{"alta", "evento", "turno_inicio", "turno_fin"}) {
		t.Fatal(q)
	}
	// Sin evento pendiente va null, y las acciones pasadas viajan con su estado.
	b.salida(comentar("123", "hola"))
	b.ok()
	b.ok()
	if x := b.leer("entrada"); !strings.Contains(x, `"evento":null`) || !strings.Contains(x, `"estado":"simulada"`) {
		t.Fatal(x)
	}
}

func TestMandatoInvalido(t *testing.T) {
	b := nuevoBanco(t)
	casos := map[string]func(*Mandato){
		"sin proposito":   func(m *Mandato) { m.Proposito = " " },
		"sin duenio":      func(m *Mandato) { m.Duenio = "" },
		"vencido":         func(m *Mandato) { m.VenceEn = b.ahora.Add(-time.Second).Format(time.RFC3339) },
		"eterno":          func(m *Mandato) { m.VenceEn = b.ahora.Add(91 * 24 * time.Hour).Format(time.RFC3339) },
		"fecha rota":      func(m *Mandato) { m.VenceEn = "mañana" },
		"imagen opcion":   func(m *Mandato) { m.Turno.Imagen = "--privileged" },
		"sin cmd":         func(m *Mandato) { m.Turno.Cmd = nil },
		"sin acciones":    func(m *Mandato) { m.Acciones = nil },
		"cpus cero":       func(m *Mandato) { m.Turno.CPUs = 0 },
		"cpus enormes":    func(m *Mandato) { m.Turno.CPUs = 64 },
		"modo raro":       func(m *Mandato) { m.Acciones[0].Modo = "ejecutar" },
		"accion sin tope": func(m *Mandato) { m.Acciones[0].PorDia = 0 },
		"accion tope":     func(m *Mandato) { m.Acciones[0].PorDia = 1001 },
		"sin campos":      func(m *Mandato) { m.Acciones[0].Campos = nil },
		"sin identidad":   func(m *Mandato) { m.Acciones[0].Identidad = nil },
		"identidad ajena": func(m *Mandato) { m.Acciones[0].Identidad = []string{"otro"} },
		"tipo repetido":   func(m *Mandato) { m.Acciones[1].Tipo = "comentar" },
	}
	// Cada tope, en cero y pasado de su máximo.
	for nombre, x := range map[string]struct {
		campo func(*Mandato) *int
		max   int
	}{
		"cadenciaMin":      {func(m *Mandato) *int { return &m.CadenciaMin }, 10080},
		"timeoutSec":       {func(m *Mandato) *int { return &m.Turno.TimeoutSec }, 1800},
		"memMb":            {func(m *Mandato) *int { return &m.Turno.MemMB }, 8192},
		"pids":             {func(m *Mandato) *int { return &m.Turno.Pids }, 1024},
		"tmpMb":            {func(m *Mandato) *int { return &m.Turno.TmpMB }, 1024},
		"turnosPorDia":     {func(m *Mandato) *int { return &m.Topes.TurnosPorDia }, 1440},
		"accionesPorTurno": {func(m *Mandato) *int { return &m.Topes.AccionesPorTurno }, 50},
		"accionesPorDia":   {func(m *Mandato) *int { return &m.Topes.AccionesPorDia }, 1000},
		"fallosSeguidos":   {func(m *Mandato) *int { return &m.Topes.FallosSeguidos }, 20},
		"eventosEnCola":    {func(m *Mandato) *int { return &m.Topes.EventosEnCola }, 1000},
		"avisosPorDia":     {func(m *Mandato) *int { return &m.Topes.AvisosPorDia }, 100},
	} {
		casos[nombre+" cero"] = func(m *Mandato) { *x.campo(m) = 0 }
		casos[nombre+" de más"] = func(m *Mandato) { *x.campo(m) = x.max + 1 }
	}
	for nombre, f := range casos {
		m := b.mandato()
		f(&m)
		j, _ := json.Marshal(m)
		if _, _, err := b.g.Alta("a", j, true); codigo(err) != "mandato_invalido" {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	j, _ := json.Marshal(b.mandato())
	for nombre, x := range map[string]string{
		"campo desconocido": strings.Replace(string(j), `"duenio"`, `"sinLimite":true,"duenio"`, 1),
		"en el turno":       strings.Replace(string(j), `"imagen"`, `"volumenes":["/"],"imagen"`, 1),
		"sobra algo":        string(j) + `{}`,
		"no es json":        "hola",
	} {
		if _, _, err := b.g.Alta("a", []byte(x), true); codigo(err) != "mandato_invalido" {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	if ids, _ := b.g.IDs(); len(ids) != 0 {
		t.Fatal(ids)
	}
	if _, _, err := b.g.Alta("../x", j, true); codigo(err) != "agente_invalido" {
		t.Fatal(err)
	}
	if _, _, err := b.g.Alta("a", j, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(b.g.dir("a")); !os.IsNotExist(err) {
		t.Fatal("sin --aplicar no se escribe nada")
	}
}

func TestElEstadoNoSeConfundeConUnWorkItem(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	ws, err := reloj.Store{Dir: b.g.Dir}.Lista()
	if err != nil || len(ws) != 0 {
		t.Fatal(ws, err)
	}
}

func TestVencidoNoCorreNiRecibeEventos(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.ahora = b.ahora.Add(31 * 24 * time.Hour)
	if _, err := b.correr(); codigo(err) != "vencido" {
		t.Fatal(err)
	}
	if _, err := b.g.Evento("a", "e2", []byte("x")); codigo(err) != "vencido" {
		t.Fatal(err)
	}
	if b.corridas() != 0 || len(b.cola()) != 1 {
		t.Fatal(b.leer("log"))
	}
	if a := b.avisos(); len(a) != 1 || a[0].Causa != "vencido" {
		t.Fatal(a)
	}
}

func TestMandatoAlteradoFrena(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	ruta := b.g.ruta("a", "mandato.json")
	x, _ := os.ReadFile(ruta)
	os.WriteFile(ruta, []byte(strings.Replace(string(x), `"turnosPorDia":50`, `"turnosPorDia":1440`, 1)), 0o600)
	if _, err := b.correr(); codigo(err) != "mandato_alterado" {
		t.Fatal(err)
	}
	if e := b.estado(); e.Frenado != "mandato_alterado" || b.corridas() != 0 {
		t.Fatal(e.Frenado, b.leer("log"))
	}
	if err := b.g.Reanudar("a", "persona-a"); codigo(err) != "mandato_alterado" {
		t.Fatal(err)
	}
	if a := b.avisos(); len(a) != 1 || a[0].Nivel != NivelProblema {
		t.Fatal("el aviso sale aunque no se le crea el tope: ", a)
	}
	// Frenado a mano antes: tampoco se reanuda.
	b.g.Frenar("a", "mirando")
	if err := b.g.Reanudar("a", "persona-a"); codigo(err) != "mandato_alterado" {
		t.Fatal(err)
	}
}

func TestAccionesContraElMandato(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	largo := strings.Repeat("x y ", 2000)
	b.salida(
		comentar("123", "hola"),
		comentar("123", "otro texto"), // misma identidad
		Propuesta{"borrar", map[string]string{"ticket": "1"}},
		Propuesta{"comentar", map[string]string{"ticket": "2", "texto": "a", "destino": "otro"}},
		Propuesta{"comentar", map[string]string{"ticket": "2"}},
		comentar("3", largo),
		etiquetar("123"),
		comentar("4", "password=hunter2"),
	)
	r := b.ok()
	quiere := []string{"simulada ", "rechazada repetida", "rechazada tipo_no_declarado", "rechazada campo_no_declarado",
		"rechazada campo_faltante", "rechazada campo_grande", "espera_ok ", "rechazada parece_credencial"}
	if got := resumido(r.Acciones); !slices.Equal(got, quiere) {
		t.Fatal(got)
	}
	aud, _ := os.ReadFile(b.g.auditoria("a"))
	if strings.Contains(string(aud), "hunter2") {
		t.Fatal("una credencial no queda en la auditoría")
	}
	// Repetida también en otro turno, aunque se repita el turno entero.
	b.salida(comentar("123", "de nuevo"), etiquetar("123"))
	if got := resumido(b.ok().Acciones); !slices.Equal(got, []string{"rechazada repetida", "rechazada repetida"}) {
		t.Fatal(got)
	}
}

func TestTopesDeAcciones(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) {
		m.Topes.AccionesPorTurno, m.Topes.AccionesPorDia = 3, 4
		m.Acciones[1].PorDia = 1
	})
	b.salida(etiquetar("1"), etiquetar("2"), comentar("1", "a"), comentar("2", "a"), comentar("3", "a"))
	want := []string{"espera_ok ", "rechazada tope_tipo", "simulada ", "simulada ", "rechazada tope_turno"}
	if got := resumido(b.ok().Acciones); !slices.Equal(got, want) {
		t.Fatal(got)
	}
	b.salida(comentar("3", "a"), comentar("4", "a"))
	if got := resumido(b.ok().Acciones); !slices.Equal(got, []string{"simulada ", "rechazada tope_dia"}) {
		t.Fatal(got)
	}
	// Al otro día (UTC) lo rechazado por tope se puede volver a proponer.
	b.ahora = b.ahora.Add(12 * time.Hour)
	if got := resumido(b.ok().Acciones); !slices.Equal(got, []string{"rechazada repetida", "simulada "}) {
		t.Fatal(got)
	}
}

func TestMuchasPropuestasSeCortan(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	var props []Propuesta
	for i := range 150 {
		props = append(props, comentar(strconv.Itoa(i), "a"))
	}
	b.salida(props...)
	if r := b.ok(); len(r.Acciones) != propuestasMax {
		t.Fatal(len(r.Acciones))
	}
	if q := b.auditado(); cuantas(q, "acciones_descartadas") != 1 || cuantas(q, "accion") != propuestasMax {
		t.Fatal(q)
	}
}

func TestAprobarPideElHashDelContenido(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.salida(etiquetar("1"), etiquetar("2"))
	r := b.ok()
	a, c := r.Acciones[0], r.Acciones[1]
	if _, err := b.g.Resolver("a", a.Clave, c.Hash, "persona-a", true); codigo(err) != "hash_distinto" {
		t.Fatal(err)
	}
	if _, err := b.g.Resolver("a", "nada", a.Hash, "persona-a", true); codigo(err) != "accion_no_existe" {
		t.Fatal(err)
	}
	// Un acciones.json editado no hereda el permiso.
	ruta := b.g.ruta("a", "acciones.json")
	orig, _ := os.ReadFile(ruta)
	os.WriteFile(ruta, []byte(strings.ReplaceAll(string(orig), `"urgente"`, `"otra"`)), 0o600)
	if _, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true); codigo(err) != "hash_distinto" {
		t.Fatal(err)
	}
	os.WriteFile(ruta, orig, 0o600)
	ok, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true)
	if err != nil || ok.Estado != Simulada || ok.Quien != "persona-a" {
		t.Fatal(ok, err)
	}
	if _, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true); codigo(err) != "accion_no_espera" {
		t.Fatal(err)
	}
	no, err := b.g.Resolver("a", c.Clave, c.Hash, "persona-a", false)
	if err != nil || no.Estado != Rechazada || no.Codigo != "persona" {
		t.Fatal(no, err)
	}
	// Lo que una persona rechazó no vuelve a preguntarse.
	if got := resumido(b.ok().Acciones); !slices.Equal(got, []string{"rechazada repetida", "rechazada repetida"}) {
		t.Fatal(got)
	}
	if x := b.leer("entrada"); strings.Contains(x, EsperaOK) || !strings.Contains(x, `"codigo":"persona"`) {
		t.Fatal("el agente ve el estado vigente: ", x)
	}
	if cuantas(b.auditado(), "decision") != 2 {
		t.Fatal(b.auditado())
	}
	var decisiones []Aviso
	for _, x := range b.avisos() {
		if x.Nivel == NivelDecision {
			decisiones = append(decisiones, x)
		}
	}
	if len(decisiones) != 2 {
		t.Fatal("un aviso por acción, una sola vez: ", decisiones)
	}
	for _, x := range []Accion{a, c} {
		if !slices.ContainsFunc(decisiones, func(d Aviso) bool {
			return strings.Contains(d.Texto, "accion "+x.Clave+" hash "+x.Hash+" ")
		}) {
			t.Fatal("el aviso trae con qué aprobar: ", decisiones)
		}
	}
}

func TestAuditoriaRotaNoDejaHacerNada(t *testing.T) {
	cortes := map[string]func(string) string{
		"ultima editada": func(s string) string {
			i := strings.LastIndex(s, `"clave":"e1"`)
			return s[:i] + `"clave":"e9"` + s[i+len(`"clave":"e1"`):]
		},
		"cortada":   func(s string) string { return s[:len(s)-10] },
		"sin fin":   func(s string) string { return strings.TrimSuffix(s, "\n") },
		"recortada": func(s string) string { return s[:strings.LastIndex(strings.TrimSuffix(s, "\n"), "\n")+1] },
		"borrada":   func(string) string { return "" },
	}
	for nombre, romper := range cortes {
		t.Run(nombre, func(t *testing.T) {
			b := nuevoBanco(t)
			b.alta()
			b.salida(etiquetar("1"))
			a := b.ok().Acciones[0]
			b.evento("e1")
			orig, _ := os.ReadFile(b.g.auditoria("a"))
			os.WriteFile(b.g.auditoria("a"), []byte(romper(string(orig))), 0o600)
			roto, antes, corridas := b.leer("log"), b.foto(), b.corridas()

			if _, err := b.correr(); codigo(err) != "auditoria" {
				t.Fatal(err)
			}
			if _, err := b.g.Evento("a", "e2", []byte("x")); codigo(err) != "auditoria" {
				t.Fatal(err)
			}
			if _, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true); codigo(err) != "auditoria" {
				t.Fatal(err)
			}
			if err := b.g.Reanudar("a", "persona-a"); codigo(err) != "auditoria" {
				t.Fatal(err)
			}
			if _, _, err := b.g.Auditoria("a", 5); codigo(err) != "auditoria" {
				t.Fatal(err)
			}
			if b.corridas() != corridas {
				t.Fatal(roto)
			}
			// Lo único que cambia es el freno.
			despues := b.foto()
			for p, x := range despues {
				if filepath.Base(p) != "estado.json" && antes[p] != x {
					t.Fatal("cambió " + p)
				}
			}
			if v, _ := b.g.Ver("a"); v.Fase != "frenado" || v.Causa != causaAuditoria || v.Esperan != 1 || v.Eventos != 1 {
				t.Fatalf("%+v", v)
			}
			if x := b.avisos(); !strings.HasPrefix(x[len(x)-1].Causa, causaAuditoria+":") {
				t.Fatal(x)
			}
			// Una persona la restaura y reanuda: no se levanta solo.
			os.WriteFile(b.g.auditoria("a"), orig, 0o600)
			if _, err := b.correr(); codigo(err) != "frenado" {
				t.Fatal(err)
			}
			if err := b.g.Reanudar("a", "persona-a"); err != nil {
				t.Fatal(err)
			}
			b.ok()
		})
	}
}

func TestAuditoriaEditadaEnElMedioSeNota(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.ok()
	orig, _ := os.ReadFile(b.g.auditoria("a"))
	lineas := strings.SplitAfter(string(orig), "\n")
	for nombre, x := range map[string]string{
		"editada": strings.Replace(string(orig), `"duenio":"persona-a"`, `"duenio":"persona-b"`, 1),
		"borrada": lineas[0] + strings.Join(lineas[2:], ""),
		"espacio": strings.Replace(string(orig), `"seq":2,`, `"seq": 2,`, 1),
	} {
		os.WriteFile(b.g.auditoria("a"), []byte(x), 0o600)
		if _, _, err := b.g.Auditoria("a", 5); codigo(err) != "auditoria" {
			t.Error(nombre, err)
		}
	}
}

func TestAuditoriaNoEscribibleNoCambiaNada(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root escribe igual")
	}
	b := nuevoBanco(t)
	b.alta()
	b.salida(etiquetar("1"))
	a := b.ok().Acciones[0]
	b.evento("e1")
	if i, _ := os.Stat(b.g.auditoria("a")); i.Mode().Perm() != 0o600 {
		t.Fatal(i.Mode())
	}
	os.Chmod(b.g.auditoria("a"), 0o400)
	antes, corridas, avisos := b.foto(), b.corridas(), len(b.avisos())
	for nombre, f := range map[string]func() error{
		"turno":   func() error { _, err := b.correr(); return err },
		"evento":  func() error { _, err := b.g.Evento("a", "e2", []byte("x")); return err },
		"aprobar": func() error { _, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true); return err },
		"frenar":  func() error { return b.g.Frenar("a", "x") },
		"baja":    func() error { return b.g.Baja("a") },
	} {
		if err := f(); codigo(err) != "auditoria" {
			t.Error(nombre, err)
		}
	}
	if !reflect.DeepEqual(antes, b.foto()) || b.corridas() != corridas || len(b.avisos()) != avisos {
		t.Fatal("cambió algo")
	}
}

func TestTurnosQueFallan(t *testing.T) {
	casos := map[string]string{
		"plazo":           `sleep 30`,
		"salida_excedida": `head -c 300000 /dev/zero; sleep 30`,
		"salida_error":    `echo "token=abc123secreto" >&2; exit 7`,
		"salida_invalida": `echo '{"resumen":"x","acciones":[],"extra":1}'`,
	}
	for quiere, sh := range casos {
		t.Run(quiere, func(t *testing.T) {
			b := nuevoBanco(t)
			b.alta()
			b.evento("e1")
			b.turno(sh)
			if quiere == "plazo" {
				b.g.PlazoMax = 300 * time.Millisecond
			}
			empezo := time.Now()
			if _, err := b.correr(); codigo(err) != quiere {
				t.Fatal(err)
			}
			if time.Since(empezo) > 20*time.Second {
				t.Fatal("no se cortó")
			}
			if !strings.Contains(b.leer("log"), "rm -f -v turno-a-1\n") || strings.TrimSpace(b.leer("vivos")) != "" {
				t.Fatal("el contenedor se borra: ", b.leer("log"))
			}
			e := b.estado()
			if c := b.cola(); len(c) != 1 || c[0].Intentos != 1 || e.FallosSeguidos != 1 || e.Hoy.Turnos != 1 || e.EnCurso != nil {
				t.Fatalf("%+v %+v", c, e)
			}
			aud, _ := os.ReadFile(b.g.auditoria("a"))
			if !strings.Contains(string(aud), `"codigo":"`+quiere+`"`) || strings.Contains(string(aud), "abc123secreto") {
				t.Fatal(string(aud))
			}
		})
	}
}

func TestContenedorQueNoSeBorraFrena(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.turno(`touch "$D/inmortal"; sleep 30`)
	b.g.PlazoMax = 300 * time.Millisecond
	if _, err := b.correr(); codigo(err) != "plazo" {
		t.Fatal(err)
	}
	if e := b.estado(); e.Frenado != "contenedor_sin_confirmar" {
		t.Fatal(e.Frenado)
	}
}

func TestEventoApartadoYFallosSeguidos(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.evento("e2")
	b.turno(`exit 1`)
	for range IntentosMax {
		b.correr()
	}
	if c := b.cola(); len(c) != 1 || c[0].Clave != "e2" {
		t.Fatal("al tercer intento se aparta: ", c)
	}
	if x, _ := os.ReadDir(b.g.ruta("a", "apartados")); len(x) != 1 || cuantas(b.auditado(), "evento_apartado") != 1 {
		t.Fatal(x)
	}
	b.correr()
	b.correr()
	if e := b.estado(); e.Frenado != "fallos_seguidos" {
		t.Fatal(e)
	}
	if _, err := b.correr(); codigo(err) != "frenado" || b.corridas() != 5 {
		t.Fatal(err, b.corridas())
	}
	if err := b.g.Reanudar("a", "persona-a"); err != nil {
		t.Fatal(err)
	}
	b.salida()
	b.ok()
	if e := b.estado(); e.FallosSeguidos != 0 || e.Frenado != "" || len(b.cola()) != 0 {
		t.Fatal(e)
	}
	var causas []string
	for _, a := range b.avisos() {
		causas = append(causas, strings.SplitN(a.Causa, ":", 2)[0])
	}
	if !slices.Equal(causas, []string{"apartado", "frenado"}) {
		t.Fatal(causas)
	}
}

func TestCaidaAMitadDeTurno(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.TurnosPorDia = 2; m.Topes.FallosSeguidos = 1 })
	b.evento("e1")
	// Lo que deja un boxd que murió entre turno_inicio y la respuesta.
	e := b.estado()
	e.EnCurso = &EnCurso{Turno: 1, Evento: 1, Contenedor: "turno-a-1", Desde: e.Alta}
	e.Turnos, e.Hoy.Turnos = 1, 1
	if err := guardar(b.g.ruta("a", "estado.json"), e); err != nil {
		t.Fatal(err)
	}
	b.escribir("vivos", "turno-a-1\n", 0o644)
	if _, err := b.correr(); codigo(err) != "frenado" {
		t.Fatal(err)
	}
	e = b.estado()
	if e.EnCurso != nil || e.FallosSeguidos != 1 || e.Hoy.Turnos != 1 || e.Hoy.Fallidos != 1 || e.Frenado != "fallos_seguidos" || b.cola()[0].Intentos != 1 {
		t.Fatalf("%+v", e)
	}
	if cuantas(b.auditado(), "turno_interrumpido") != 1 || !strings.Contains(b.leer("log"), "rm -f -v turno-a-1\n") || b.corridas() != 0 {
		t.Fatal(b.auditado(), b.leer("log"))
	}
}

func TestSinMemoriaSeSalteaSinPerderElEvento(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.disp = 1050
	for range 3 {
		if _, err := b.correr(); codigo(err) != "sin_lugar" {
			t.Fatal(err)
		}
	}
	e := b.estado()
	if b.corridas() != 0 || len(b.cola()) != 1 || e.Hoy.Turnos != 0 || e.FallosSeguidos != 0 || cuantas(b.auditado(), "sin_turno") != 1 {
		t.Fatal(e, b.auditado())
	}
	if x, _ := os.ReadDir(filepath.Join(b.g.Nodo.Dir, "cola")); len(x) != 0 {
		t.Fatal("un agente no hace cola")
	}
	b.disp = 12000
	b.ok()
	if len(b.cola()) != 0 {
		t.Fatal("quedó el evento")
	}
}

func TestTrabasDeAgenteYDeNodo(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	soltar, _, err := trabar(b.g.ruta("a", "turno.lock"), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.correr(); codigo(err) != "ocupado" {
		t.Fatal(err)
	}
	soltar()
	nodo, err := b.g.nodoLibre()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.correr(); codigo(err) != "nodo_ocupado" || b.corridas() != 0 {
		t.Fatal(err)
	}
	b.g.Paralelos = 2
	b.ok()
	nodo()
}

// Mientras un turno corre entran eventos y un freno; lo que conteste se descarta.
func TestFrenarYEncolarDuranteUnTurno(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.salida(comentar("1", "a"))
	b.turno(`touch "$D/adentro"; while [ ! -e "$D/seguir" ]; do sleep 0.05; done; cat "$D/salida"`)
	fin := make(chan error)
	go func() { _, err := b.correr(); fin <- err }()
	for i := 0; b.leerExiste("adentro") == false; i++ {
		if i > 200 {
			t.Fatal("el turno no arrancó")
		}
		time.Sleep(20 * time.Millisecond)
	}
	b.evento("e2")
	if err := b.g.Frenar("a", "basta"); err != nil {
		t.Fatal(err)
	}
	b.escribir("seguir", "", 0o644)
	if err := <-fin; codigo(err) != "frenado" {
		t.Fatal(err)
	}
	e := b.estado()
	if e.Frenado != "persona" || e.EnCurso != nil || e.Hoy.Aceptadas != 0 || e.FallosSeguidos != 0 || len(b.cola()) != 2 {
		t.Fatalf("%+v", e)
	}
	if cuantas(b.auditado(), "turno_descartado") != 1 {
		t.Fatal(b.auditado())
	}
}

func (b *banco) leerExiste(n string) bool {
	_, err := os.Stat(filepath.Join(b.dir, n))
	return err == nil
}

func TestEventosDuplicadosColaYTamanio(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	if dup, err := b.g.Evento("a", "e1", []byte("x")); !dup || err != nil {
		t.Fatal(dup, err)
	}
	b.ok()
	if dup, _ := b.g.Evento("a", "e1", []byte("x")); !dup || len(b.cola()) != 0 {
		t.Fatal("la clave sigue siendo duplicada después de atendida")
	}
	b.evento("e2")
	b.evento("e3")
	b.evento("e4")
	if _, err := b.g.Evento("a", "e5", []byte("texto suelto")); codigo(err) != "cola_llena" || cuantas(b.auditado(), "cola_llena") != 1 {
		t.Fatal(err)
	}
	if x := b.avisos(); len(x) != 1 || x[0].Causa != "tope:eventos:2026-03-10" {
		t.Fatal("la cola llena se avisa: ", x)
	}
	if _, err := b.g.Evento("a", "e6", make([]byte, EventoMax+1)); codigo(err) != "evento_grande" {
		t.Fatal(err)
	}
	// Lo que no entró se puede volver a mandar, y lo que no es JSON viaja como texto.
	b.ok()
	if _, err := b.g.Evento("a", "e5", []byte("texto suelto")); err != nil || string(b.cola()[2].Datos) != `"texto suelto"` {
		t.Fatal(err, b.cola())
	}
}

func TestTopeDeTurnosPorDia(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.TurnosPorDia = 2 })
	b.ok()
	b.ok()
	for range 2 {
		if _, err := b.correr(); codigo(err) != "tope_turnos" {
			t.Fatal(err)
		}
	}
	// Otro Gestor (un boxd nuevo) lee los mismos contadores.
	otro := b.g
	if _, err := otro.Turno(context.Background(), "a"); codigo(err) != "tope_turnos" || b.corridas() != 2 {
		t.Fatal(err)
	}
	if a := b.avisos(); len(a) != 1 || a[0].Causa != "tope:turnos:2026-03-10" {
		t.Fatal(a)
	}
	// La fecha es UTC aunque el reloj venga en otra zona.
	b.ahora = time.Date(2026, 3, 10, 22, 0, 0, 0, time.FixedZone("x", -3*3600))
	b.ok()
}

func TestTopeDeAvisosYFalloDelAviso(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.AvisosPorDia = 3 })
	b.salida(etiquetar("1"), etiquetar("2"), etiquetar("3"), etiquetar("4"))
	b.ok()
	b.g.avisarPendientes("a")
	a := b.avisos()
	if len(a) != 3 || a[0].Nivel != NivelDecision || a[1].Nivel != NivelDecision || !strings.HasPrefix(a[2].Causa, "tope:avisos") || a[2].Duenio != "persona-a" {
		t.Fatal(a)
	}

	b = nuevoBanco(t)
	b.alta()
	b.escribir("aviso-roto", "", 0o644)
	b.salida(etiquetar("1"))
	b.ok() // que falle el aviso no rompe el turno
	if cuantas(b.auditado(), "aviso_fallo") != 1 {
		t.Fatal(b.auditado())
	}
	os.Remove(filepath.Join(b.dir, "aviso-roto"))
	b.g.avisarPendientes("a")
	if len(b.avisos()) != 1 {
		t.Fatal("un intento por minuto y por causa: ", b.avisos())
	}
	b.ahora = b.ahora.Add(time.Minute)
	b.g.avisarPendientes("a")
	b.g.avisarPendientes("a")
	if len(b.avisos()) != 2 {
		t.Fatal("el que falló se reintenta, y una vez que sale no se repite: ", b.avisos())
	}
}

func TestAvisoConPlazo(t *testing.T) {
	b := nuevoBanco(t)
	b.escribir("aviso", "#!/bin/sh\nsleep 30\n", 0o755)
	antes := plazoAviso
	plazoAviso = 200 * time.Millisecond
	defer func() { plazoAviso = antes }()
	empezo := time.Now()
	if err := b.g.enviar(Aviso{}); err == nil || time.Since(empezo) > 10*time.Second {
		t.Fatal(err)
	}
}

func TestTic(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	paso := func() Paso {
		t.Helper()
		p, err := b.g.Tic(context.Background())
		if err != nil || len(p) != 1 {
			t.Fatal(p, err)
		}
		return p[0]
	}
	if p := paso(); p.Codigo != "" || p.Resultado == nil {
		t.Fatalf("el primer tic corre: %+v", p)
	}
	b.ahora = b.ahora.Add(30 * time.Minute)
	if p := paso(); p.Codigo != "no_toca" {
		t.Fatal(p)
	}
	b.evento("e1") // un evento no espera a la cadencia
	if p := paso(); p.Resultado == nil || p.Resultado.Evento != "e1" {
		t.Fatal(p)
	}
	b.ahora = b.ahora.Add(time.Hour)
	if p := paso(); p.Resultado == nil || p.Atrasado {
		t.Fatal(p)
	}
	// Más de dos cadencias sin despertar.
	b.ahora = b.ahora.Add(3*time.Hour + time.Second)
	if v, _ := b.g.Ver("a"); !v.Atrasado {
		t.Fatalf("%+v", v)
	}
	if p := paso(); !p.Atrasado || p.Resultado == nil {
		t.Fatal(p)
	}
	b.g.Frenar("a", "vacaciones")
	if p := paso(); p.Codigo != "frenado" {
		t.Fatal(p)
	}
	// El resumen de ayer sale una vez.
	b.ahora = b.ahora.Add(24 * time.Hour)
	paso()
	paso()
	var niveles []string
	for _, a := range b.avisos() {
		niveles = append(niveles, a.Nivel+" "+strings.SplitN(a.Causa, ":", 2)[0])
	}
	if !slices.Equal(niveles, []string{"problema atrasado", "problema frenado", "resumen resumen"}) {
		t.Fatal(niveles)
	}
}

func TestBajaConservaLaAuditoria(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.escribir("vivos", "turno-a-7\n", 0o644)
	if err := b.g.Baja("a"); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(b.leer("vivos")) != "" {
		t.Fatal("corta el turno que corra")
	}
	if _, err := b.correr(); codigo(err) != "baja" {
		t.Fatal(err)
	}
	if _, err := b.g.Evento("a", "e2", []byte("x")); codigo(err) != "baja" {
		t.Fatal(err)
	}
	if q := b.auditado(); !slices.Equal(q, []string{"alta", "evento", "baja"}) {
		t.Fatal(q)
	}
	j, _ := json.Marshal(b.mandato())
	if _, _, err := b.g.Alta("a", j, true); codigo(err) != "ya_existe" {
		t.Fatal(err)
	}
}

func TestElEjemploEsUnMandatoValido(t *testing.T) {
	x, err := os.ReadFile("../../../examples/mandato.agente.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LeerMandato(x, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}
