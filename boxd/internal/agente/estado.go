package agente

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// Contadores de un día UTC.
type Contadores struct {
	Dia        string         `json:"dia,omitempty"`
	Turnos     int            `json:"turnos,omitempty"`
	Fallidos   int            `json:"fallidos,omitempty"`
	Aceptadas  int            `json:"aceptadas,omitempty"`
	Rechazadas int            `json:"rechazadas,omitempty"`
	PorTipo    map[string]int `json:"porTipo,omitempty"`
	// Violaciones: propuestas fuera del mandato (cuentan para rechazosPorDia).
	Violaciones int `json:"violaciones,omitempty"`
	// Duplicados, ColaLlena y SinTurnos: cuántas veces pasó. Se auditan las primeras
	// auditadasPorDia.
	Duplicados int `json:"duplicados,omitempty"`
	ColaLlena  int `json:"colaLlena,omitempty"`
	SinTurnos  int `json:"sinTurnos,omitempty"`
	// Avisos enviados (o en vuelo) por nivel, y las causas cuyo envío ya falló.
	Avisos       map[string]int `json:"avisos,omitempty"`
	AvisosFallos []string       `json:"avisosFallos,omitempty"`
}

// auditadasPorDia: cuántas veces por día se audita cada causa que se puede repetir sin fin.
const auditadasPorDia = 20

// Omitidas es la línea que queda debida cuando una causa pasó su tope de líneas.
type Omitidas struct {
	Dia   string `json:"dia"`
	Que   string `json:"que"`
	Total int    `json:"total"`
}

// EnCurso es la marca de un turno empezado. Si alguien tiene la traba del turno y la marca
// sigue ahí, el boxd que lo corría murió.
type EnCurso struct {
	Turno      int    `json:"turno"`
	Evento     int    `json:"evento,omitempty"`
	Contenedor string `json:"contenedor"`
	Desde      string `json:"desde"`
}

// Estado es estado.json. Solo lo escribe boxd, después de auditar (salvo el freno por
// auditoría rota y la contabilidad de los avisos).
type Estado struct {
	ID         string `json:"id"`
	Alta       string `json:"alta"`
	MandatoSHA string `json:"mandatoSha"`
	// ImagenID es el Id local de la imagen del alta: los turnos corren ese, no el nombre.
	ImagenID    string `json:"imagenId"`
	Baja        bool   `json:"baja,omitempty"`
	Frenado     string `json:"frenado,omitempty"`
	FrenadoEn   string `json:"frenadoEn,omitempty"`
	FrenoMotivo string `json:"frenoMotivo,omitempty"`
	// Hora es la más nueva que boxd auditó: si el reloj queda antes, el agente no corre.
	Hora       string `json:"hora"`
	RelojAtras bool   `json:"relojAtras,omitempty"`

	Turnos         int      `json:"turnos"`
	UltimoTurno    string   `json:"ultimoTurno,omitempty"`
	FallosSeguidos int      `json:"fallosSeguidos"`
	EnCurso        *EnCurso `json:"enCurso,omitempty"`
	// Atendido: el evento del último turno que terminó bien; si su archivo sigue, se borra.
	Atendido int `json:"atendido,omitempty"`
	// SinTurno: por qué no se corrió la última vez (se audita cuando cambia).
	SinTurno string     `json:"sinTurno,omitempty"`
	Hoy      Contadores `json:"hoy"`
	Anterior Contadores `json:"anterior"`
	Omitidas []Omitidas `json:"omitidas,omitempty"`
	// Ultimas: las últimas acciones dentro del mandato, para contarle al agente qué pasó.
	Ultimas []Accion `json:"ultimas,omitempty"`
	Eventos int      `json:"eventos"`
	// Apartados: los eventos que fallaron IntentosMax veces.
	Apartados []int `json:"apartados,omitempty"`
	// Topes: a qué topes se llegó hoy.
	TopesHoy []string `json:"topesHoy,omitempty"`
	// PorAvisar esperan salir; Avisadas son las causas que ya salieron; Intentos, cuándo
	// se intentó cada una por última vez.
	PorAvisar []Aviso           `json:"porAvisar,omitempty"`
	Avisadas  []string          `json:"avisadas,omitempty"`
	Intentos  map[string]string `json:"intentos,omitempty"`
	// AudSeq y AudHash: la última línea de auditoría que respalda este estado. Con ellas
	// se nota si a la auditoría le sacaron el final.
	AudSeq  int    `json:"audSeq"`
	AudHash string `json:"audHash"`
}

// rodar pasa los contadores al día de ahora. Solo avanza: un reloj que retrocede no
// devuelve el presupuesto de un día ya usado.
func (e *Estado) rodar(ahora time.Time) {
	dia := ahora.UTC().Format("2006-01-02")
	if dia <= e.Hoy.Dia {
		return
	}
	h := e.Hoy
	if h.Turnos > 0 || h.Aceptadas > 0 || h.Rechazadas > 0 {
		e.Anterior = h
	}
	for _, x := range []Omitidas{{h.Dia, "evento_duplicado", h.Duplicados}, {h.Dia, "cola_llena", h.ColaLlena}, {h.Dia, "sin_turno", h.SinTurnos}} {
		if x.Total > auditadasPorDia {
			e.Omitidas = append(e.Omitidas, x)
		}
	}
	e.Hoy = Contadores{Dia: dia}
	e.TopesHoy = nil
}

// margenReloj: un atraso menor se toma como ajuste del reloj.
const margenReloj = 5 * time.Minute

func (e Estado) relojAtras(ahora time.Time) bool {
	t, err := time.Parse(time.RFC3339, e.Hora)
	return err == nil && ahora.Before(t.Add(-margenReloj))
}

// Gestor opera los agentes de un nodo.
type Gestor struct {
	// Dir es el --estado-dir de boxd.
	Dir     string
	Docker  string
	Runtime string
	// Nodo es la admisión por memoria que comparten con los gates.
	Nodo reloj.Nodo
	// Paralelos: turnos a la vez en el nodo. 0 es 1.
	Paralelos int
	// AvisoCmd recibe cada aviso por stdin. Vacío: no se avisa.
	AvisoCmd string
	Ahora    func() time.Time
	Dormir   func(time.Duration)
	// PlazoMax acorta el plazo de los turnos (tests). 0: el del mandato.
	PlazoMax time.Duration
}

func (g Gestor) ahora() time.Time {
	if g.Ahora != nil {
		return g.Ahora()
	}
	return time.Now()
}

func (g Gestor) raiz() string               { return filepath.Join(g.Dir, "agentes") }
func (g Gestor) dir(id string) string       { return filepath.Join(g.raiz(), id) }
func (g Gestor) ruta(id, n string) string   { return filepath.Join(g.raiz(), id, n) }
func (g Gestor) auditoria(id string) string { return g.ruta(id, "auditoria.jsonl") }

func fallo(codigo, mensaje string) error { return &reloj.Error{Codigo: codigo, Mensaje: mensaje} }

// trabar toma un flock. Con esperar en falso vuelve con ocupado si otro lo tiene.
func trabar(ruta string, esperar bool) (soltar func(), ocupado bool, err error) {
	if err := os.MkdirAll(filepath.Dir(ruta), 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(ruta, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	modo := syscall.LOCK_EX
	if !esperar {
		modo |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), modo); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, false, nil
}

func guardar(ruta string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return escribirSeguro(ruta, b)
}

// escribirSeguro reemplaza el archivo entero o no lo toca.
func escribirSeguro(ruta string, b []byte) error {
	tmp := ruta + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, ruta)
}

func (g Gestor) leerEstado(id string) (Estado, error) {
	var e Estado
	if err := reloj.ValidarID(id); err != nil {
		return e, fallo("agente_invalido", "el id solo admite letras, numeros, punto, _ y -")
	}
	b, err := os.ReadFile(g.ruta(id, "estado.json"))
	if errors.Is(err, os.ErrNotExist) {
		return e, fallo("agente_no_existe", "no hay alta para el agente "+id)
	}
	if err != nil {
		return e, err
	}
	return e, json.Unmarshal(b, &e)
}

// IDs son los agentes del nodo, incluidos los dados de baja.
func (g Gestor) IDs() ([]string, error) {
	ents, err := os.ReadDir(g.raiz())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ents {
		if d.IsDir() && reloj.ValidarID(d.Name()) == nil {
			if _, err := os.Stat(g.ruta(d.Name(), "estado.json")); err == nil {
				out = append(out, d.Name())
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// cambio es un agente con su traba de estado tomada: el único lugar desde donde se escribe.
type cambio struct {
	g     Gestor
	e     Estado
	m     Mandato
	ult   Entrada
	ahora time.Time
}

// anotar agrega a la auditoría. Va siempre antes del cambio que describe.
func (c *cambio) anotar(que string, datos map[string]any) error {
	ult, err := anotar(c.g.auditoria(c.e.ID), c.ult, c.ahora, que, datos)
	if err != nil {
		return fallo("auditoria", "no se pudo escribir la auditoría, no se hizo nada: "+err.Error())
	}
	c.ult = ult
	c.e.AudSeq, c.e.AudHash = ult.Seq, ult.Hash
	if ult.TS > c.e.Hora { // RFC3339 en UTC: el orden del texto es el del tiempo
		c.e.Hora = ult.TS
	}
	return nil
}

func (c *cambio) guardar() error { return guardar(c.g.ruta(c.e.ID, "estado.json"), c.e) }

// frenar deja al agente frenado hasta que una persona lo reanude.
func (c *cambio) frenar(causa, motivo string) error {
	if err := c.anotar("frenado", map[string]any{"causa": causa, "motivo": limpio(motivo)}); err != nil {
		return err
	}
	c.e.Frenado, c.e.FrenadoEn, c.e.FrenoMotivo = causa, c.ahora.UTC().Format(time.RFC3339Nano), limpio(motivo)
	return c.guardar()
}

const causaAuditoria = "auditoria_rota"

// integra valida la última línea contra el estado.
func (g Gestor) integra(e Estado) (Entrada, error) {
	ult, err := ultima(g.auditoria(e.ID))
	if err != nil {
		return ult, err
	}
	if ult.Seq < e.AudSeq || (ult.Seq == e.AudSeq && ult.Hash != e.AudHash) {
		return ult, rota("le faltan líneas al final")
	}
	return ult, nil
}

// con corre f con la traba de estado, después de completar lo que una caída dejó a medias.
// Si la auditoría está rota frena al agente (es lo único que se escribe sin auditar, y solo
// restringe) y no corre f. Si el mandato guardado no es el del alta, frena y sigue: f ve
// e.Frenado.
func (g Gestor) con(id string, f func(c *cambio) error) error {
	if _, err := g.leerEstado(id); err != nil {
		return err
	}
	soltar, _, err := trabar(g.ruta(id, "estado.lock"), true)
	if err != nil {
		return err
	}
	recienRota := false
	defer func() {
		soltar()
		if recienRota {
			g.avisarAuditoria(id)
		}
	}()
	e, err := g.leerEstado(id)
	if err != nil {
		return err
	}
	c := &cambio{g: g, e: e, ahora: g.ahora()}
	c.ult, err = g.integra(e)
	if errors.Is(err, errRota) {
		if e.Frenado != causaAuditoria {
			c.e.Frenado, c.e.FrenadoEn, c.e.FrenoMotivo = causaAuditoria, c.ahora.UTC().Format(time.RFC3339Nano), err.Error()
			if g2 := c.guardar(); g2 != nil {
				return g2
			}
			recienRota = true
		}
		return fallo("auditoria", err.Error())
	}
	if err != nil {
		return fallo("auditoria", err.Error())
	}
	c.e.rodar(c.ahora)
	m, errM := g.mandato(e)
	c.m = m
	if err := c.reconciliar(); err != nil {
		return err
	}
	if len(c.e.Omitidas) > 0 {
		for _, o := range c.e.Omitidas {
			if err := c.anotar("omitidas", map[string]any{"dia": o.Dia, "causa": o.Que, "total": o.Total, "auditadas": auditadasPorDia}); err != nil {
				return err
			}
		}
		c.e.Omitidas = nil
		if err := c.guardar(); err != nil {
			return err
		}
	}
	if atras := c.e.relojAtras(c.ahora); atras != c.e.RelojAtras && !c.e.Baja {
		if atras {
			if err := c.anotar("reloj_atras", map[string]any{"hora": c.e.Hora}); err != nil {
				return err
			}
		}
		c.e.RelojAtras = atras
		if atras {
			if err := c.guardar(); err != nil {
				return err
			}
		}
	}
	if errM != nil && c.e.Frenado == "" && !c.e.Baja {
		if err := c.frenar("mandato_alterado", errM.Error()); err != nil {
			return err
		}
	}
	return f(c)
}

// reconciliar completa los cambios ya auditados que una caída dejó a medias. Corre con la
// traba tomada: si algo quedó así, quien lo escribía murió.
func (c *cambio) reconciliar() error {
	g, id := c.g, c.e.ID
	var u struct {
		Turno int `json:"turno"`
		Seq   int `json:"seq"`
	}
	if c.ult.Seq > 0 {
		_ = json.Unmarshal(c.ult.Datos, &u)
	}
	// El turno terminó (turno_fin auditado) y no llegó a guardarse.
	if en := c.e.EnCurso; en != nil && c.ult.Que == "turno_fin" && u.Turno == en.Turno {
		c.e.Atendido, c.e.EnCurso, c.e.FallosSeguidos = en.Evento, nil, 0
		c.e.AudSeq, c.e.AudHash = c.ult.Seq, c.ult.Hash
		if err := c.guardar(); err != nil {
			return err
		}
	}
	if c.e.Atendido != 0 {
		if err := os.Remove(g.rutaEvento(id, c.e.Atendido)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	// Eventos preparados que no llegaron a la cola.
	nuevos, err := filepath.Glob(filepath.Join(g.ruta(id, "eventos"), "*"+sufijoNuevo))
	if err != nil {
		return err
	}
	for _, ruta := range nuevos {
		var ev Evento
		b, err := os.ReadFile(ruta)
		if err != nil {
			return err
		}
		auditado := json.Unmarshal(b, &ev) == nil && ev.Seq > 0 &&
			(ev.Seq <= c.e.Eventos || (c.ult.Que == "evento" && u.Seq == ev.Seq))
		if !auditado {
			if err := os.Remove(ruta); err != nil {
				return err
			}
			continue
		}
		if ev.Seq > c.e.Eventos {
			c.e.Eventos = ev.Seq
			c.e.AudSeq, c.e.AudHash = c.ult.Seq, c.ult.Hash
			if err := c.guardar(); err != nil {
				return err
			}
		}
		if err := g.encolado(id, ev); err != nil {
			return err
		}
	}
	return nil
}

// mandato lee la copia del alta y confirma que no cambió.
func (g Gestor) mandato(e Estado) (Mandato, error) {
	var m Mandato
	b, err := os.ReadFile(g.ruta(e.ID, "mandato.json"))
	if err != nil {
		return m, fallo("mandato_alterado", "no se pudo leer el mandato guardado")
	}
	if sumar(b) != e.MandatoSHA {
		return m, fallo("mandato_alterado", "el mandato guardado no es el del alta")
	}
	if err := estricto(b, &m); err != nil {
		return Mandato{}, fallo("mandato_alterado", "el mandato guardado no se puede leer")
	}
	return m, nil
}

// negativa dice por qué el agente no puede trabajar, o nil.
func (c *cambio) negativa() error {
	switch {
	case c.e.Baja:
		return fallo("baja", "el agente está dado de baja")
	case c.m.VenceEn == "" || c.e.Frenado == "mandato_alterado":
		return fallo("mandato_alterado", "el mandato guardado no es el del alta: hay que dar de alta otro agente")
	case c.e.relojAtras(c.ahora):
		return fallo("reloj_atras", "el reloj del nodo está atrás de la última línea de auditoría ("+c.e.Hora+")")
	case !c.ahora.Before(c.m.Vence()):
		return fallo("vencido", "el agente venció el "+c.m.VenceEn+": hay que dar de alta otro")
	case c.e.Frenado != "":
		return fallo("frenado", "frenado ("+c.e.Frenado+"): "+c.e.FrenoMotivo)
	}
	return nil
}

// Alta crea el agente. Con aplicar en falso solo valida.
func (g Gestor) Alta(id string, mandato []byte, aplicar bool) (Mandato, string, error) {
	if err := reloj.ValidarID(id); err != nil {
		return Mandato{}, "", fallo("agente_invalido", "el id solo admite letras, numeros, punto, _ y -")
	}
	ahora := g.ahora()
	m, err := LeerMandato(mandato, ahora)
	if err != nil {
		return m, "", err
	}
	sha := sumar(mandato)
	imagen := ""
	existe := fallo("ya_existe", "ya hay un agente "+id+" (su historia se conserva aunque esté de baja): usá otro id")
	if _, err := os.Stat(g.ruta(id, "estado.json")); err == nil {
		return m, sha, existe
	}
	if !aplicar {
		return m, sha, nil
	}
	if imagen, err = g.resolverImagen(m.Turno.Imagen); err != nil {
		return m, sha, err
	}
	soltar, _, err := trabar(g.ruta(id, "estado.lock"), true)
	if err != nil {
		return m, sha, err
	}
	defer soltar()
	if _, err := os.Stat(g.ruta(id, "estado.json")); err == nil {
		return m, sha, existe
	}
	c := &cambio{g: g, e: Estado{ID: id, Alta: ahora.UTC().Format(time.RFC3339), MandatoSHA: sha, ImagenID: imagen}, ahora: ahora}
	// Un alta que se cortó antes del estado deja líneas: la cadena sigue.
	if c.ult, err = ultima(g.auditoria(id)); err != nil {
		return m, sha, fallo("auditoria", err.Error())
	}
	if err := c.anotar("alta", map[string]any{"mandatoSha": sha, "imagen": m.Turno.Imagen, "imagenId": imagen, "duenio": limpio(m.Duenio), "proposito": limpio(m.Proposito), "venceEn": m.VenceEn}); err != nil {
		return m, sha, err
	}
	if err := os.WriteFile(g.ruta(id, "mandato.json"), mandato, 0o600); err != nil {
		return m, sha, err
	}
	c.e.rodar(ahora)
	return m, sha, c.guardar()
}

// Frenar lo pide una persona (o boxd). No corta un turno que ya corre: lo que conteste se descarta.
func (g Gestor) Frenar(id, motivo string) error {
	if motivo == "" {
		return fallo("uso", "falta --motivo")
	}
	err := g.con(id, func(c *cambio) error {
		if c.e.Baja {
			return fallo("baja", "el agente está dado de baja")
		}
		return c.frenar("persona", motivo)
	})
	if err == nil {
		g.avisarPendientes(id)
	}
	return err
}

// Reanudar levanta un freno. No levanta un mandato alterado, un vencido ni una auditoría rota.
func (g Gestor) Reanudar(id, quien string) error {
	if quien == "" {
		return fallo("uso", "falta --quien")
	}
	return g.con(id, func(c *cambio) error {
		atras := c.e.relojAtras(c.ahora)
		if c.e.Frenado == "" && !atras {
			return fallo("no_frenado", "el agente no está frenado")
		}
		if err := c.negativa(); err != nil {
			if cod := err.(*reloj.Error).Codigo; cod != "frenado" && cod != "reloj_atras" {
				return err
			}
		}
		if err := c.anotar("reanudado", map[string]any{"quien": limpio(quien), "causa": c.e.Frenado, "relojAtras": atras}); err != nil {
			return err
		}
		c.e.Frenado, c.e.FrenadoEn, c.e.FrenoMotivo, c.e.FallosSeguidos = "", "", "", 0
		c.e.Hoy.Violaciones = 0
		if atras {
			// Una persona acepta el reloj actual. Los contadores del día se conservan.
			c.e.Hora, c.e.RelojAtras = c.ahora.UTC().Format(time.RFC3339), false
			c.e.Hoy.Dia = c.ahora.UTC().Format("2006-01-02")
		}
		return c.guardar()
	})
}

// Baja es definitiva. La auditoría, el mandato y las acciones quedan; la cola se borra. Corta
// además un turno que esté corriendo.
func (g Gestor) Baja(id string) error {
	err := g.con(id, func(c *cambio) error {
		if c.e.Baja {
			return fallo("baja", "el agente ya está dado de baja")
		}
		if err := c.anotar("baja", map[string]any{}); err != nil {
			return err
		}
		c.e.Baja = true
		if err := c.guardar(); err != nil {
			return err
		}
		return os.RemoveAll(g.ruta(id, "eventos"))
	})
	if err != nil {
		return err
	}
	return g.borrar(id, "")
}
