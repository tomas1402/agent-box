// Package agente son los agentes continuos: viven semanas, pero solo corren de a turnos
// descartables. Ver docs/agentes-continuos.md.
//
// Todo vive en <estado-dir>/agentes/<id>/ (un subdirectorio: ni Store.Lista ni el panel lo
// leen como work item).
package agente

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// VigenciaMax es lo más lejos que puede estar venceEn: no hay agentes eternos.
const VigenciaMax = 90 * 24 * time.Hour

// Modos de una acción.
const (
	ModoEnsayo  = "ensayo"
	ModoAprobar = "aprobar"
	ModoAuto    = "auto"
)

// Mandato es lo que el operador le permite a un agente. boxd guarda una copia y su hash.
type Mandato struct {
	Proposito   string       `json:"proposito"`
	Duenio      string       `json:"duenio"`
	VenceEn     string       `json:"venceEn"`
	CadenciaMin int          `json:"cadenciaMin"`
	Turno       TurnoCfg     `json:"turno"`
	Topes       Topes        `json:"topes"`
	Acciones    []TipoAccion `json:"acciones"`
}

// TurnoCfg es el contenedor de un turno.
type TurnoCfg struct {
	Imagen     string   `json:"imagen"`
	Cmd        []string `json:"cmd"`
	TimeoutSec int      `json:"timeoutSec"`
	MemMB      int      `json:"memMb"`
	CPUs       float64  `json:"cpus"`
	Pids       int      `json:"pids"`
	TmpMB      int      `json:"tmpMb"`
}

// Topes son los límites del agente. Todos son obligatorios.
type Topes struct {
	TurnosPorDia     int `json:"turnosPorDia"`
	AccionesPorTurno int `json:"accionesPorTurno"`
	AccionesPorDia   int `json:"accionesPorDia"`
	FallosSeguidos   int `json:"fallosSeguidos"`
	EventosEnCola    int `json:"eventosEnCola"`
	AvisosPorDia     int `json:"avisosPorDia"`
	// RechazosPorDia: propuestas fuera del mandato que se toleran en un día antes de frenar.
	RechazosPorDia int `json:"rechazosPorDia"`
}

// TipoAccion es una acción que el agente puede proponer.
type TipoAccion struct {
	Tipo   string   `json:"tipo"`
	Modo   string   `json:"modo"`
	PorDia int      `json:"porDia"`
	Campos []string `json:"campos"`
	// Identidad: los campos que hacen que dos acciones sean la misma.
	Identidad []string `json:"identidad"`
}

// Vence es venceEn como hora. Cero si no se puede leer (y entonces está vencido).
func (m Mandato) Vence() time.Time {
	t, _ := time.Parse(time.RFC3339, m.VenceEn)
	return t
}

func (m Mandato) cadencia() time.Duration { return time.Duration(m.CadenciaMin) * time.Minute }

func (m Mandato) tipo(nombre string) (TipoAccion, bool) {
	for _, a := range m.Acciones {
		if a.Tipo == nombre {
			return a, true
		}
	}
	return TipoAccion{}, false
}

var (
	// La imagen no puede empezar con "-": docker la leería como una opción.
	reImagen = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
	reNombre = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,63}$`)
)

// estricto decodifica un único valor JSON: un campo desconocido o algo después es un error.
func estricto(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return fmt.Errorf("sobra contenido después del objeto")
	}
	return nil
}

func invalido(f string, a ...any) error {
	return &reloj.Error{Codigo: "mandato_invalido", Mensaje: fmt.Sprintf(f, a...)}
}

// LeerMandato decodifica y valida un mandato nuevo.
func LeerMandato(b []byte, ahora time.Time) (Mandato, error) {
	var m Mandato
	if err := estricto(b, &m); err != nil {
		return Mandato{}, invalido("no se pudo leer: %v", err)
	}
	return m, m.validar(ahora)
}

func (m Mandato) validar(ahora time.Time) error {
	if t := strings.TrimSpace(m.Proposito); t == "" || len(t) > 500 {
		return invalido("proposito es obligatorio y de hasta 500 bytes")
	}
	if t := strings.TrimSpace(m.Duenio); t == "" || len(t) > 200 {
		return invalido("duenio es obligatorio y de hasta 200 bytes")
	}
	v, err := time.Parse(time.RFC3339, m.VenceEn)
	if err != nil {
		return invalido("venceEn va en RFC3339 (2027-01-31T00:00:00Z)")
	}
	if !v.After(ahora) || v.Sub(ahora) > VigenciaMax {
		return invalido("venceEn tiene que ser futuro y a 90 días como mucho")
	}
	t := m.Turno
	for _, x := range []struct {
		nombre        string
		val, min, max int
	}{
		{"cadenciaMin", m.CadenciaMin, 1, 10080},
		{"turno.timeoutSec", t.TimeoutSec, 1, 1800},
		{"turno.memMb", t.MemMB, 16, 8192},
		{"turno.pids", t.Pids, 1, 1024},
		{"turno.tmpMb", t.TmpMB, 1, 1024},
		{"topes.turnosPorDia", m.Topes.TurnosPorDia, 1, 1440},
		{"topes.accionesPorTurno", m.Topes.AccionesPorTurno, 1, 50},
		{"topes.accionesPorDia", m.Topes.AccionesPorDia, 1, 1000},
		{"topes.fallosSeguidos", m.Topes.FallosSeguidos, 1, 20},
		{"topes.eventosEnCola", m.Topes.EventosEnCola, 1, 1000},
		{"topes.avisosPorDia", m.Topes.AvisosPorDia, 1, 100},
		{"topes.rechazosPorDia", m.Topes.RechazosPorDia, 1, 1000},
	} {
		if x.val < x.min || x.val > x.max {
			return invalido("%s va entre %d y %d", x.nombre, x.min, x.max)
		}
	}
	if !(t.CPUs >= 0.01 && t.CPUs <= 16) {
		return invalido("turno.cpus va entre 0.01 y 16")
	}
	if !reImagen.MatchString(t.Imagen) {
		return invalido("turno.imagen no es el nombre de una imagen")
	}
	largo := 0
	for _, a := range t.Cmd {
		largo += len(a)
		if strings.ContainsRune(a, 0) {
			return invalido("turno.cmd no admite bytes nulos")
		}
	}
	if len(t.Cmd) == 0 || len(t.Cmd) > 64 || t.Cmd[0] == "" || largo > 8192 {
		return invalido("turno.cmd es un argv de 1 a 64 argumentos y hasta 8 KB")
	}
	if len(m.Acciones) == 0 || len(m.Acciones) > 20 {
		return invalido("acciones lleva de 1 a 20 tipos")
	}
	tipos := map[string]bool{}
	for _, a := range m.Acciones {
		if !reNombre.MatchString(a.Tipo) || tipos[a.Tipo] {
			return invalido("tipo de acción inválido o repetido: %q", a.Tipo)
		}
		tipos[a.Tipo] = true
		if a.Modo != ModoEnsayo && a.Modo != ModoAprobar && a.Modo != ModoAuto {
			return invalido("%s: modo es ensayo, aprobar o auto", a.Tipo)
		}
		if a.PorDia < 1 || a.PorDia > 1000 {
			return invalido("%s: porDia va entre 1 y 1000", a.Tipo)
		}
		campos := map[string]bool{}
		for _, c := range a.Campos {
			if !reNombre.MatchString(c) || campos[c] {
				return invalido("%s: campo inválido o repetido: %q", a.Tipo, c)
			}
			campos[c] = true
		}
		if len(campos) == 0 || len(campos) > 20 {
			return invalido("%s: campos lleva de 1 a 20 nombres", a.Tipo)
		}
		vistos := map[string]bool{}
		for _, c := range a.Identidad {
			if !campos[c] || vistos[c] {
				return invalido("%s: identidad es un subconjunto de campos, sin repetir", a.Tipo)
			}
			vistos[c] = true
		}
		if len(vistos) == 0 {
			return invalido("%s: identidad no puede estar vacía", a.Tipo)
		}
	}
	return nil
}
