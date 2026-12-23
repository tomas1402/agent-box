package agente

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func (b *banco) tic() []Paso {
	b.t.Helper()
	p, err := b.g.Tic(context.Background())
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

func (b *banco) causas() []string {
	var out []string
	for _, a := range b.avisos() {
		out = append(out, a.Causa)
	}
	return out
}

func conPrefijo(s []string, p string) (n int) {
	for _, x := range s {
		if strings.HasPrefix(x, p) {
			n++
		}
	}
	return
}

// 1. Lo que se guarda no crece, no anida de más y contar la cola no la lee.
func TestEventosGuardadosAcotados(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	anidado := func(n int) []byte { return []byte(strings.Repeat("[", n) + strings.Repeat("]", n)) }
	for _, n := range []int{33, 9000, 20000} {
		if _, err := b.g.Evento("a", "hondo"+strconv.Itoa(n), anidado(n)); codigo(err) != "evento_profundo" {
			t.Fatal(n, err)
		}
	}
	if _, err := b.g.Evento("a", "justo", anidado(32)); err != nil {
		t.Fatal(err)
	}
	// Los corchetes dentro de un texto no anidan.
	grande := `{"t": "` + strings.Repeat("[", 100) + strings.Repeat("<&>", 20000) + `"}`
	if _, err := b.g.Evento("a", "grande", []byte(grande)); err != nil {
		t.Fatal(err)
	}
	i, err := os.Stat(b.g.rutaEvento("a", 2))
	if err != nil || i.Size() > EventoMax+512 {
		t.Fatal("se escribe compacto y sin escapar: ", i.Size(), err)
	}
	// Entra en 64 KB pero guardado pasa: se rechaza.
	if _, err := b.g.Evento("a", "ceros", make([]byte, EventoMax)); codigo(err) != "evento_grande" {
		t.Fatal(err)
	}
	// Un archivo de la cola que no se puede leer cuenta igual: no se abre.
	os.WriteFile(b.g.rutaEvento("a", 90), []byte("{"), 0o600)
	if _, err := b.g.Evento("a", "otro", []byte("x")); codigo(err) != "cola_llena" {
		t.Fatal(err)
	}
}

// 2. El reloj solo avanza.
func TestRelojQueRetrocede(t *testing.T) {
	b := nuevoBanco(t)
	b.ahora = time.Date(2026, 3, 11, 0, 1, 0, 0, time.UTC)
	b.alta(func(m *Mandato) { m.Topes.TurnosPorDia = 2 })
	b.ok()
	b.ok()
	// Unos minutos atrás, cruzando la medianoche: vale el día guardado.
	b.ahora = b.ahora.Add(-3 * time.Minute)
	if _, err := b.correr(); codigo(err) != "tope_turnos" {
		t.Fatal(err)
	}
	b.ahora = b.ahora.Add(-24 * time.Hour)
	for range 3 {
		if _, err := b.correr(); codigo(err) != "reloj_atras" {
			t.Fatal(err)
		}
		b.ahora = b.ahora.Add(time.Minute)
		b.tic()
	}
	if cuantas(b.auditado(), "reloj_atras") != 1 || conPrefijo(b.causas(), "reloj_atras:") != 1 || b.corridas() != 2 {
		t.Fatal(b.auditado(), b.causas())
	}
	if v, _ := b.g.Ver("a"); v.Causa != "reloj_atras" || v.Hoy.Turnos != 2 {
		t.Fatalf("%+v", v)
	}
	b.evento("e1")
	if err := b.g.Reanudar("a", "persona-a"); err != nil {
		t.Fatal(err)
	}
	// Aceptado el reloj, los contadores del día no se regalan.
	if _, err := b.correr(); codigo(err) != "tope_turnos" {
		t.Fatal(err)
	}
}

// 3. La imagen se fija en el alta.
func TestImagenDelAlta(t *testing.T) {
	b := nuevoBanco(t)
	j, _ := json.Marshal(b.mandato())
	b.escribir("volumenes", `{"/datos":{}}`, 0o644)
	if _, _, err := b.g.Alta("a", j, true); codigo(err) != "mandato_invalido" || !strings.Contains(err.Error(), "VOLUME") {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(b.dir, "volumenes"))
	b.escribir("sin-imagen", "", 0o644)
	if _, _, err := b.g.Alta("a", j, true); codigo(err) != "imagen_ausente" {
		t.Fatal(err)
	}
	os.Remove(filepath.Join(b.dir, "sin-imagen"))
	b.alta()
	id := "sha256:" + strings.Repeat("a", 64)
	aud, _ := os.ReadFile(b.g.auditoria("a"))
	if b.estado().ImagenID != id || !strings.Contains(string(aud), `"imagenId":"`+id+`"`) {
		t.Fatal(string(aud))
	}
}

// 13. Una causa del nodo no gasta intentos del evento, pero sí cuenta en la racha.
func TestFalloDeInfraestructura(t *testing.T) {
	casos := map[string]struct {
		romper func(*banco)
		codigo string
	}{
		"imagen borrada":  {func(b *banco) { b.escribir("sin-imagen", "", 0o644) }, "imagen_ausente"},
		"docker no corre": {func(b *banco) { b.turno(`exit 125`) }, "infra_docker"},
		"docker caído": {func(b *banco) {
			b.escribir("docker", "#!/bin/sh\necho 'Cannot connect to the Docker daemon' >&2; exit 1\n", 0o755)
		}, "docker"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			b := nuevoBanco(t)
			b.alta(func(m *Mandato) { m.Topes.FallosSeguidos = 4 })
			b.evento("e1")
			c.romper(b)
			for range 3 {
				if _, err := b.correr(); codigo(err) != c.codigo {
					t.Fatal(err)
				}
			}
			if x := b.cola(); len(x) != 1 || x[0].Intentos != 0 || b.estado().FallosSeguidos != 3 {
				t.Fatal(x, b.estado().FallosSeguidos)
			}
			b.correr()
			if e := b.estado(); e.Frenado != "fallos_seguidos" || len(b.cola()) != 1 {
				t.Fatal(e.Frenado)
			}
		})
	}
}

// 4. Lo que se puede repetir sin fin no llena la auditoría, tampoco frenado.
func TestRepeticionesAuditadasConTope(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.evento("e2")
	b.evento("e3")
	b.g.Frenar("a", "pausa")
	for i := range 50 {
		b.g.Evento("a", "e1", []byte("x"))
		b.g.Evento("a", "n"+strconv.Itoa(i), []byte("x"))
	}
	q := b.auditado()
	if cuantas(q, "evento_duplicado") != auditadasPorDia || cuantas(q, "cola_llena") != auditadasPorDia {
		t.Fatal(cuantas(q, "evento_duplicado"), cuantas(q, "cola_llena"))
	}
	b.ahora = b.ahora.Add(24 * time.Hour)
	b.tic()
	b.tic()
	aud, _ := os.ReadFile(b.g.auditoria("a"))
	if cuantas(b.auditado(), "omitidas") != 2 || !strings.Contains(string(aud), `"causa":"cola_llena","dia":"2026-03-10","total":50`) {
		t.Fatal(string(aud))
	}
}

// 5. acciones.json se poda sin perder que no se repite; la auditoría se lee por líneas.
func TestPodaDeAcciones(t *testing.T) {
	max0, edad0 := accionesMax, accionesEdad
	defer func() { accionesMax, accionesEdad = max0, edad0 }()
	accionesMax = 2
	b := nuevoBanco(t)
	b.alta()
	b.salida(comentar("1", "a"), etiquetar("9"))
	b.ok()
	for _, n := range []string{"2", "3", "4"} {
		b.ahora = b.ahora.Add(time.Minute)
		b.salida(comentar(n, "a"))
		b.ok()
	}
	quedan, _ := b.g.acciones("a")
	podadas, _ := b.g.repetidas("a")
	if len(quedan) != 3 || len(podadas) != 2 {
		t.Fatal("dos resueltas y la que espera OK: ", len(quedan), len(podadas))
	}
	b.salida(comentar("1", "otra vez"), comentar("2", "otra vez"))
	if got := resumido(b.ok().Acciones); !slices.Equal(got, []string{"rechazada repetida", "rechazada repetida"}) {
		t.Fatal(got)
	}
	// Por edad.
	accionesEdad = time.Hour
	b.ahora = b.ahora.Add(2 * time.Hour)
	b.salida(comentar("5", "a"))
	b.ok()
	if quedan, _ = b.g.acciones("a"); len(quedan) != 2 {
		t.Fatal(len(quedan))
	}
	total, ultimas, err := b.g.Auditoria("a", 3)
	if err != nil || len(ultimas) != 3 || total <= 3 || ultimas[2].Seq != total {
		t.Fatal(total, len(ultimas), err)
	}
}

// 7. tic borra lo que no tiene un turno vivo, también de baja, frenado o vencido.
func TestTicBorraContenedoresSinTurno(t *testing.T) {
	for nombre, dejar := range map[string]func(*banco){
		"baja":    func(b *banco) { b.g.Baja("a") },
		"frenado": func(b *banco) { b.g.Frenar("a", "x") },
		"vencido": func(b *banco) { b.ahora = b.ahora.Add(60 * 24 * time.Hour) },
	} {
		t.Run(nombre, func(t *testing.T) {
			b := nuevoBanco(t)
			b.alta()
			dejar(b)
			b.escribir("vivos", "turno-a-3\n", 0o644)
			vivo, _, err := trabar(b.g.ruta("a", "turno.lock"), false)
			if err != nil {
				t.Fatal(err)
			}
			b.tic()
			if strings.TrimSpace(b.leer("vivos")) != "turno-a-3" {
				t.Fatal("un turno vivo no se toca")
			}
			vivo()
			b.tic()
			if strings.TrimSpace(b.leer("vivos")) != "" || !strings.Contains(b.leer("log"), "rm -f -v turno-a-3\n") {
				t.Fatal(b.leer("log"))
			}
		})
	}
}

// 12. tic deja la marca que mira el vigía, y la renueva mientras sigue corriendo.
func TestTicDejaSuMarca(t *testing.T) {
	antes := latidoCada
	latidoCada = 50 * time.Millisecond
	defer func() { latidoCada = antes }()
	b := nuevoBanco(t)
	marca := filepath.Join(b.g.raiz(), ".nodo", "ultimo-tic")
	b.tic()
	if _, err := os.Stat(marca); err != nil {
		t.Fatal(err)
	}
	b.alta()
	b.turno(`sleep 0.3; rm "` + marca + `"; sleep 0.5; [ -e "` + marca + `" ] && touch "$D/latio"; echo '{"resumen":"x","acciones":[]}'`)
	b.tic()
	if !b.leerExiste("latio") {
		t.Fatal("un turno largo no puede parecer un timer muerto")
	}
}

// 8 y 9. Nada con caracteres de control ni nada que haya que tapar llega a una persona.
func TestCaracteresDeControlYCredenciales(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.AccionesPorTurno = 50 })
	malos := []string{"a\rb", "a\x1b[2Jb", "a\u0085b", "a\u202eb", "a\u200bb", "a\x00b", "a\u2028b"}
	var props []Propuesta
	for i, x := range malos {
		props = append(props, comentar(strconv.Itoa(i), x))
	}
	props = append(props, Propuesta{"comentar\x1b", map[string]string{}}, etiquetar("con\ttab y\nsalto"),
		comentar("90", "password=hunter2"), comentar("Bearer abcdefgh12345678", "x"))
	b.salida(props...)
	r := b.ok()
	for i := range len(malos) + 1 {
		if r.Acciones[i].Codigo != "caracter_de_control" {
			t.Fatalf("%d: %q %s", i, r.Acciones[i].Campos, r.Acciones[i].Codigo)
		}
	}
	n := len(malos) + 1
	if got := resumido(r.Acciones[n:]); !slices.Equal(got, []string{"espera_ok ", "rechazada parece_credencial", "rechazada parece_credencial"}) {
		t.Fatal(got)
	}
	for _, f := range []string{b.g.auditoria("a"), b.g.ruta("a", "acciones.json"), b.g.ruta("a", "estado.json"), filepath.Join(b.dir, "avisos")} {
		x, _ := os.ReadFile(f)
		for _, secreto := range []string{"hunter2", "abcdefgh12345678", "\x1b", "\u202e", "\\u001b"} {
			if strings.Contains(string(x), secreto) {
				t.Errorf("%s tiene %q", filepath.Base(f), secreto)
			}
		}
	}
}

// 10. Al agente no le vuelve su texto libre, y violar el mandato tiene tope.
func TestUltimasSinTextoLibreYTopeDeRechazos(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.RechazosPorDia = 3 })
	largo := strings.Repeat("ñ ", 80)
	b.salida(comentar(largo, "texto libre del agente"), comentar(largo, "repetida"),
		Propuesta{"inventado", map[string]string{"nota": "otra instrucción"}},
		Propuesta{"comentar", map[string]string{"ticket": "1", "texto": "x", "colado": "más texto"}})
	b.ok()
	b.salida()
	b.ok()
	x := b.leer("entrada")
	var in entradaTurno
	if err := json.Unmarshal([]byte(x), &in); err != nil {
		t.Fatal(err)
	}
	for _, no := range []string{"texto libre", "otra instrucción", "más texto", "inventado", "colado"} {
		if strings.Contains(x, no) {
			t.Fatal("vuelve " + no + ": " + x)
		}
	}
	if len(in.Ultimas) != 2 || in.RechazadasPorMandato != 2 || in.Ultimas[0].Clave == "" || in.Ultimas[1].Codigo != "repetida" ||
		len(in.Ultimas[0].Campos) != 1 || len([]rune(in.Ultimas[0].Campos["ticket"])) != identidadMax {
		t.Fatal(x)
	}
	// Las repetidas no cuentan; la tercera fuera del mandato frena y corta el turno ahí.
	b.salida(comentar(largo, "y"), Propuesta{"inventado", nil}, comentar("2", "a"))
	r := b.ok()
	if got := resumido(r.Acciones); !slices.Equal(got, []string{"rechazada repetida", "rechazada tipo_no_declarado"}) {
		t.Fatal(got)
	}
	if e := b.estado(); e.Frenado != "rechazos" || conPrefijo(b.causas(), "frenado:rechazos") != 1 {
		t.Fatal(e.Frenado, b.causas())
	}
	if err := b.g.Reanudar("a", "persona-a"); err != nil {
		t.Fatal(err)
	}
	b.salida(Propuesta{"inventado", nil})
	b.ok()
	if b.estado().Frenado != "" {
		t.Fatal("reanudar empieza de cero la cuenta")
	}
}

// 11. Cada nivel tiene su cupo, y un envío que falla no lo gasta.
func TestCuposSeparadosYReintentos(t *testing.T) {
	b := nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.AvisosPorDia = 2 })
	b.salida(etiquetar("1"), etiquetar("2"), etiquetar("3"))
	b.ok()
	b.g.Frenar("a", "mirando")
	c := b.causas()
	if conPrefijo(c, "decision:") != 1 || conPrefijo(c, "tope:avisos:decision") != 1 || conPrefijo(c, "frenado:") != 1 {
		t.Fatal("las decisiones no gastan el cupo de problemas: ", c)
	}

	b = nuevoBanco(t)
	b.alta(func(m *Mandato) { m.Topes.AvisosPorDia = 2 })
	b.escribir("aviso-roto", "", 0o644)
	b.g.Frenar("a", "mirando")
	for range 5 {
		b.ahora = b.ahora.Add(time.Minute)
		b.tic()
		b.tic() // el mismo minuto: no reintenta
	}
	if n := len(b.avisos()); n != 6 {
		t.Fatal("un intento por minuto: ", n)
	}
	e := b.estado()
	if e.Hoy.Avisos[NivelProblema] != 0 || len(e.Avisadas) != 0 || cuantas(b.auditado(), "aviso_fallo") != 1 {
		t.Fatal("fallar no gasta cupo, no marca la causa y se audita una vez: ", e.Hoy, e.Avisadas, b.auditado())
	}
	os.Remove(filepath.Join(b.dir, "aviso-roto"))
	b.ahora = b.ahora.Add(time.Minute)
	b.tic()
	b.ahora = b.ahora.Add(time.Minute)
	b.tic()
	if len(b.avisos()) != 7 || len(b.estado().Avisadas) != 1 {
		t.Fatal(b.avisos())
	}
}

// 11. Un aviso de una sola vez (atrasado) no se pierde si el envío falla.
func TestAvisoDeUnaVezSeReintenta(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	b.tic()
	b.ahora = b.ahora.Add(5 * time.Hour)
	b.escribir("aviso-roto", "", 0o644)
	b.tic()
	os.Remove(filepath.Join(b.dir, "aviso-roto"))
	b.ahora = b.ahora.Add(time.Minute)
	b.tic()
	if c := b.causas(); conPrefijo(c, "atrasado:") != 2 || len(b.estado().PorAvisar) != 0 {
		t.Fatal(c)
	}
}

func TestAvisosDeAuditoriaHastaQueSalen(t *testing.T) {
	b := nuevoBanco(t)
	b.alta()
	orig, _ := os.ReadFile(b.g.auditoria("a"))
	os.WriteFile(b.g.auditoria("a"), orig[:len(orig)-5], 0o600)
	b.escribir("aviso-roto", "", 0o644)
	b.tic()
	b.ahora = b.ahora.Add(time.Minute)
	b.tic()
	os.Remove(filepath.Join(b.dir, "aviso-roto"))
	for range 3 {
		b.ahora = b.ahora.Add(time.Minute)
		b.tic()
	}
	if c := b.causas(); len(c) != 3 || conPrefijo(c, "auditoria_rota:") != 3 {
		t.Fatal(c)
	}

	if os.Geteuid() == 0 {
		t.Skip("root escribe igual")
	}
	b = nuevoBanco(t)
	b.alta()
	os.WriteFile(b.g.ruta("a", "turno.lock"), nil, 0o600)
	os.WriteFile(b.g.ruta("a", "estado.lock"), nil, 0o600)
	os.Chmod(b.g.auditoria("a"), 0o400)
	os.Chmod(b.g.dir("a"), 0o500) // ni el estado se puede guardar
	defer os.Chmod(b.g.dir("a"), 0o700)
	for range 3 {
		b.tic()
	}
	if c := b.causas(); len(c) != 3 || conPrefijo(c, "auditoria_no_escribible:") != 3 {
		t.Fatal("uno por tic: ", c)
	}
}

// 13. Una caída entre los pasos de un evento se completa en la pasada siguiente.
func TestReconciliarEventos(t *testing.T) {
	// preparar deja el evento 1 auditado; estadoViejo dice si el estado llegó a guardarse.
	preparar := func(t *testing.T, estadoViejo bool) *banco {
		b := nuevoBanco(t)
		b.alta()
		antes, _ := os.ReadFile(b.g.ruta("a", "estado.json"))
		b.evento("e1")
		ruta := b.g.rutaEvento("a", 1)
		os.Rename(ruta, ruta+sufijoNuevo)
		os.Remove(b.g.ruta("a", "claves.json"))
		if estadoViejo {
			os.WriteFile(b.g.ruta("a", "estado.json"), antes, 0o600)
		}
		return b
	}
	for nombre, viejo := range map[string]bool{"auditado sin estado": true, "estado sin encolar": false} {
		t.Run(nombre, func(t *testing.T) {
			b := preparar(t, viejo)
			b.tic()
			if x := b.leer("entrada"); !strings.Contains(x, `"clave":"e1"`) || b.estado().Eventos != 1 {
				t.Fatal(x)
			}
			if dup, err := b.g.Evento("a", "e1", []byte("x")); !dup || err != nil {
				t.Fatal("la clave quedó: ", dup, err)
			}
			b.auditado()
		})
	}
	t.Run("sin auditar", func(t *testing.T) {
		b := nuevoBanco(t)
		b.alta()
		os.MkdirAll(b.g.ruta("a", "eventos"), 0o700)
		os.WriteFile(b.g.rutaEvento("a", 1)+sufijoNuevo, []byte(`{"seq":1,"clave":"e1","datos":1}`), 0o600)
		b.tic()
		if x, _ := os.ReadDir(b.g.ruta("a", "eventos")); len(x) != 0 || !strings.Contains(b.leer("entrada"), `"evento":null`) {
			t.Fatal(x)
		}
	})
	t.Run("atendido sin borrar", func(t *testing.T) {
		b := nuevoBanco(t)
		b.alta()
		b.evento("e1")
		copia, _ := os.ReadFile(b.g.rutaEvento("a", 1))
		b.ok()
		os.WriteFile(b.g.rutaEvento("a", 1), copia, 0o600)
		b.ok()
		if !strings.Contains(b.leer("entrada"), `"evento":null`) || len(b.cola()) != 0 {
			t.Fatal("se reprocesó: ", b.leer("entrada"))
		}
	})
	t.Run("turno_fin sin guardar", func(t *testing.T) {
		b := nuevoBanco(t)
		b.alta()
		b.evento("e1")
		copia, _ := os.ReadFile(b.g.rutaEvento("a", 1))
		b.ok()
		_, es, _ := b.g.Auditoria("a", 2)
		e := b.estado()
		e.EnCurso, e.Atendido = &EnCurso{Turno: 1, Evento: 1}, 0
		e.AudSeq, e.AudHash = es[0].Seq, es[0].Hash
		guardar(b.g.ruta("a", "estado.json"), e)
		os.WriteFile(b.g.rutaEvento("a", 1), copia, 0o600)
		b.ok()
		if e := b.estado(); e.FallosSeguidos != 0 || cuantas(b.auditado(), "turno_interrumpido") != 0 || !strings.Contains(b.leer("entrada"), `"evento":null`) {
			t.Fatal(b.auditado(), b.leer("entrada"))
		}
	})
}

// 14. Si no se puede auditar, no se juzga ni se guarda ninguna acción.
func TestJuzgarCortaSiFallaLaAuditoria(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root escribe igual")
	}
	b := nuevoBanco(t)
	b.alta()
	b.evento("e1")
	b.salida(comentar("1", "a"), etiquetar("2"))
	b.turno(`chmod 400 "` + b.g.auditoria("a") + `"; cat "$D/salida"`)
	if _, err := b.correr(); codigo(err) != "auditoria" {
		t.Fatal(err)
	}
	e := b.estado()
	if a, _ := b.g.acciones("a"); len(a) != 0 || e.Hoy.Aceptadas != 0 || len(e.Ultimas) != 0 || e.EnCurso == nil || len(b.cola()) != 1 {
		t.Fatalf("%v %+v", a, e)
	}
}

// 14. No se aprueba con el agente frenado, vencido o de baja.
func TestNoSeApruebaSiNoPuedeTrabajar(t *testing.T) {
	for quiere, dejar := range map[string]func(*banco){
		"frenado": func(b *banco) { b.g.Frenar("a", "x") },
		"vencido": func(b *banco) { b.ahora = b.ahora.Add(60 * 24 * time.Hour) },
		"baja":    func(b *banco) { b.g.Baja("a") },
	} {
		t.Run(quiere, func(t *testing.T) {
			b := nuevoBanco(t)
			b.alta()
			b.salida(etiquetar("1"))
			a := b.ok().Acciones[0]
			dejar(b)
			if _, err := b.g.Resolver("a", a.Clave, a.Hash, "persona-a", true); codigo(err) != quiere {
				t.Fatal(err)
			}
			if x, _ := b.g.acciones("a"); x[a.Clave].Estado != EsperaOK {
				t.Fatal(x)
			}
		})
	}
}
