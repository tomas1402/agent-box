// Package reloj es el estado del work item fuera del agente.
// El agente no escribe estos archivos. Publicar vuelve a correr los gates
// pineados en el alta y solo entonces arma el comentario y el PR.
package reloj

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

type Fase string

const (
	Admitido   Fase = "admitido"
	Trabajando Fase = "trabajando"
	Listo      Fase = "listo"
	Frenado    Fase = "frenado"
	Escalado   Fase = "escalado"
	// Cerrado: el PR de la rama se mergeo por fuera del reloj (push o PR a mano). No dice
	// nada de los gates; solo saca al WI del trabajo en curso.
	Cerrado Fase = "cerrado"
)

// Tope de publicar seguidos que fallan en el mismo gate.
const TopeFallos = 3

var idOK = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

type Gate struct {
	Nombre string `json:"nombre"`
	Cmd    string `json:"cmd"`
	Hard   bool   `json:"hard"`
	// TimeoutSec en cero usa GateTimeoutDefault.
	TimeoutSec int `json:"timeoutSec,omitempty"`
	// MemMB es la memoria que pide el gate (memMb del harness). Sin ella, lo aprendido del
	// pico de la última corrida verde, o el burst del nodo.
	MemMB int `json:"memMb,omitempty"`
}

type Tracker struct {
	Provider string `json:"provider"`
	Repo     string `json:"repo"`
	OrgURL   string `json:"orgUrl,omitempty"`
	Project  string `json:"project,omitempty"`
	// Remote: la URL https del repo, si no sale de orgUrl + project + repo.
	Remote string `json:"remote,omitempty"`
}

// WI es el reloj de un work item. Gates, e2e y baseline se copian en el alta
// y publicar no vuelve a leer el worktree: el agente puede editar esos archivos.
type WI struct {
	ID       string `json:"id"`
	Fase     Fase   `json:"fase"`
	Worktree string `json:"worktree"`
	Gates    []Gate `json:"gates"`
	E2E      string `json:"e2e,omitempty"`
	// Setup son los comandos que dejan la caja lista (npm ci). Los corre preparar.
	Setup []string `json:"setup,omitempty"`
	// Reglas del harness y la revisión vigente, si la hay.
	Reglas    Reglas     `json:"reglas,omitempty"`
	Veredicto *Veredicto `json:"veredicto,omitempty"`
	// CargaRepo y CargaUS pisan el default de carga de boxd (repo: del harness; US: de boxd refinar).
	CargaRepo *CargaOverride `json:"cargaRepo,omitempty"`
	// Stack local declarado por el harness y la ruta del reporte resumen del gate de carga.
	Stack        *StackCfg      `json:"stack,omitempty"`
	CargaReporte string         `json:"cargaReporte,omitempty"`
	CargaUS      *CargaOverride `json:"cargaUS,omitempty"`
	// Ticket es el work item dado en el alta (número o "ninguno"). Vacío: ver NumeroTicket.
	Ticket string `json:"ticket,omitempty"`
	// Urgente: la caja va por el carril urgente (ver urgente.go).
	Urgente *Urgente `json:"urgente,omitempty"`
	// Titulo es el del work item. Con él se titula el PR.
	Titulo string `json:"titulo,omitempty"`
	// Feature junta varios WI en un solo informe: un stack de PRs de la misma
	// entrega. Orden desempata (1, 2, 3). Vacío: el informe es de este WI solo.
	Feature string `json:"feature,omitempty"`
	Orden   int    `json:"orden,omitempty"`
	// Rama es la rama a la que publica el WI. La fija boxd en el alta (RamaDestino); publicar
	// no la vuelve a leer del worktree.
	Rama string `json:"rama,omitempty"`
	// Modelo: "clon" (la caja solo ve su clon; el trabajo sale por bundle) o "viejo" (la
	// caja tiene montado el .git común del clon). Un estado sin el campo es del modelo viejo.
	Modelo string `json:"modelo"`
	// Remoto es la URL a la que se publica. Sale del harness o de `caja alta --remoto` y se
	// valida contra el tracker (ValidarRemoto); nunca del origin del clon, que edita el agente.
	Remoto string `json:"remoto,omitempty"`
	// RemotoOrigen: "operador" si la URL la pasó el operador en el alta. Cualquier otra URL
	// del estado se vuelve a derivar del tracker.
	RemotoOrigen string `json:"remotoOrigen,omitempty"`
	// MigracionRota: migrar falló y no pudo volver atrás del todo. Hasta que una persona lo
	// resuelva, publicar se niega.
	MigracionRota *MigracionRota `json:"migracionRota,omitempty"`
	// Clon: el .git del clon del que cuelga el worktree de una caja de modelo viejo. Lo
	// registra el operador (o sale de <workspace>/<tracker.repo>); nunca del .git del worktree.
	Clon          string         `json:"clon,omitempty"`
	PRTarget      string         `json:"prTarget,omitempty"`
	BranchPrefix  string         `json:"branchPrefix,omitempty"`
	PRTitlePrefix string         `json:"prTitlePrefix,omitempty"`
	Tracker       Tracker        `json:"tracker"`
	Baseline      map[string]int `json:"baseline,omitempty"`
	// BaseSHA es el commit del worktree en el alta. testsConCodigo lo mira cuando
	// el diff contra prTarget está vacío: el cambio se commiteó en la rama destino.
	BaseSHA        string     `json:"baseSha,omitempty"`
	Viajes         []ViajePin `json:"viajes,omitempty"`
	Huecos         []string   `json:"huecos,omitempty"`
	Esperando      []string   `json:"esperando,omitempty"`
	FallosSeguidos int        `json:"fallosSeguidos"`
	// Raised: a run raised the ceiling of the box and has not ended. With the lock free, its boxd died.
	Raised     bool   `json:"raised,omitempty"`
	UltimoGate string `json:"ultimoGate,omitempty"`
	UltimoPaso string `json:"ultimoPaso,omitempty"`
	// PR es la URL del pull request que dejo publicar; Comentado, el commit que ya se
	// comento en el WI (un reintento sobre el mismo commit no vuelve a comentar).
	PR        string `json:"pr,omitempty"`
	Comentado string `json:"comentado,omitempty"`
	// Adjuntado es el commit cuyo reporte e2e ya se subió al WI.
	Adjuntado string `json:"adjuntado,omitempty"`
	// Plan es el plan de e2e (un journey por AC) y su revisión; Historial, por AC, lo
	// que boxd vio correr en cada paso. Los dos viven en el host, no en el worktree.
	Plan      *Plan              `json:"plan,omitempty"`
	Historial map[string]*HistAC `json:"historial,omitempty"`
	Actividad *Actividad         `json:"actividad,omitempty"`
	Corrida   *Corrida           `json:"corrida,omitempty"`
	Eventos   []Evento           `json:"eventos,omitempty"`
	// Abierta es la primera vez que el reloj tocó este WI. No se recorta con el anillo.
	Abierta string `json:"abierta,omitempty"`
	// Sesiones son los tramos de trabajo, partidos por un silencio de HuecoSesion.
	// El anillo de eventos se recorta; esto no.
	Sesiones    []Sesion `json:"sesiones,omitempty"`
	Actualizado string   `json:"actualizado"`

	// Lo que sigue es el contrato del latido para el plugin de avisos (docs/contract.md).
	// Fallo: el último gate rojo, legible. Se borra cuando ese gate pasa.
	Fallo *Fallo `json:"fallo,omitempty"`
	// Enfriada: la caja se paró por inactividad; el worktree queda y cualquier verbo la
	// vuelve a arrancar.
	Enfriada      bool   `json:"enfriada,omitempty"`
	EnfriadaDesde string `json:"enfriadaDesde,omitempty"`
	// Cola: el gate espera lugar en el nodo.
	Cola *EnCola `json:"cola,omitempty"`
	// HeadMergeado: el commit del PR mergeado que confirmó el tracker (lo anota cerrar).
	HeadMergeado string `json:"headMergeado,omitempty"`
	// Quemada: boxd borró todo lo de la caja en el nodo; este archivo es la lápida.
	Quemada        bool          `json:"quemada,omitempty"`
	QuemadaTS      string        `json:"quemadaTs,omitempty"`
	QuemaBloqueada *BloqueoQuema `json:"quemaBloqueada,omitempty"`
	// QuietaDias: días sin actividad real. Lo calcula `lista` al mostrar (DiasQuieta) cuando
	// pasa el umbral; no se guarda.
	QuietaDias int `json:"quietaDias,omitempty"`
}

type Store struct {
	Dir string
	// Workspace es el WORKSPACE del nodo (box.env). Con él boxd ubica el clon de una caja
	// de modelo viejo en <workspace>/<tracker.repo>/.git. Vacío: solo vale el clon del estado.
	Workspace string
}

func ValidarID(id string) error {
	if !idOK.MatchString(id) {
		return &Error{Codigo: "wi_invalido", Mensaje: "the id only allows letters, numbers, dot, _ and -"}
	}
	return nil
}

func (s Store) path(id string) (string, error) {
	if err := ValidarID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.Dir, id+".json"), nil
}

func (s Store) Load(id string) (WI, error) {
	p, err := s.path(id)
	if err != nil {
		return WI{}, err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return WI{}, &Error{Codigo: "wi_no_admitido", Mensaje: "this WI has no box created"}
		}
		return WI{}, err
	}
	var w WI
	if err := json.Unmarshal(b, &w); err != nil {
		return WI{}, err
	}
	if w.Modelo == "" {
		w.Modelo = ModeloViejo
	}
	registrarRaiz(w.Worktree)
	return w, nil
}

// Existe dice si boxd ya conoce el WI, aunque su estado no se pueda leer.
func (s Store) Existe(id string) bool {
	p, err := s.path(id)
	if err != nil {
		return false
	}
	_, err = os.Lstat(p)
	return !errors.Is(err, os.ErrNotExist)
}

func (s Store) Save(w WI) error {
	if err := ValidarID(w.ID); err != nil {
		return err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	registrarRaiz(w.Worktree)
	p, err := s.path(w.ID)
	if err != nil {
		return err
	}
	w.QuietaDias = 0
	b, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func anotarFallo(w *WI, gate string, ahora time.Time) {
	if w.UltimoGate == gate {
		w.FallosSeguidos++
	} else {
		w.UltimoGate = gate
		w.FallosSeguidos = 1
	}
	if w.FallosSeguidos >= TopeFallos {
		w.ponerFase(Escalado, ahora, gate)
	} else {
		w.ponerFase(Frenado, ahora, gate)
	}
}

func marcarListo(w *WI, ahora time.Time) {
	w.ponerFase(Listo, ahora, "")
	w.FallosSeguidos = 0
	w.UltimoGate = ""
}

// Destrabar lo pide una persona. Baja el contador para que publicar vuelva a correr.
func Destrabar(s Store, id string, ahora time.Time) (WI, error) {
	w, err := s.Load(id)
	if err != nil {
		return WI{}, err
	}
	if w.Fase != Escalado && w.Fase != Frenado {
		return WI{}, &Error{Codigo: "no_frenado", Mensaje: "only a stopped or escalated WI can be unblocked"}
	}
	w.evento(ahora, "fase", "destrabado", string(w.Fase))
	w.Fase = Frenado
	w.FallosSeguidos = 0
	w.UltimoGate = ""
	w.Actualizado = ahora.Format(time.RFC3339)
	if err := s.Save(w); err != nil {
		return WI{}, err
	}
	return w, nil
}

// Reabrir saca un WI de listo. Sirve cuando el PR se abandonó o cuando el listo
// lo dejó un ensayo de una versión vieja. Lo pide una persona.
func Reabrir(s Store, id string, ahora time.Time) (WI, error) {
	w, err := s.Load(id)
	if err != nil {
		return WI{}, err
	}
	if !Terminado(w.Fase) {
		return WI{}, &Error{Codigo: "no_listo", Mensaje: "only a ready or closed WI can be reopened"}
	}
	w.ponerFase(Trabajando, ahora, "reabierto")
	if err := s.Save(w); err != nil {
		return WI{}, err
	}
	return w, nil
}

type Error struct {
	Codigo  string
	Mensaje string
}

func (e *Error) Error() string {
	if e.Mensaje == "" {
		return e.Codigo
	}
	return e.Codigo + ": " + e.Mensaje
}
