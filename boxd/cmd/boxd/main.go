// Command boxd es el reloj del host: crea la caja de un work item, corre sus gates desde afuera
// y publica el PR solo con evidencia. Sin --aplicar no corre gates ni arma el PR; con
// --salida registro (el default) anota los comandos del tracker sin ejecutarlos, y con
// --salida ejecutar los corre con la CLI del proveedor (az o gh).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/agente"
	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// version se pisa al compilar: go build -ldflags "-X main.version=v0.1.0".
var version = "dev"

// ejecutorPreflight corre los comandos del preflight. Los tests lo cambian por uno falso.
var ejecutorPreflight reloj.Ejecutor = reloj.EjecutorReal

const ayuda = `boxd: el reloj de agent-box. Una caja por work item; el PR sale solo si los
gates dan cero cuando los corre boxd, no el agente.

  boxd [opciones] <verbo> [opciones del verbo]

Verbos
  caja alta --wi ID --worktree DIR --config harness.json [--titulo T]
            [--ticket N|ninguno] [--urgente] [--sin-preflight]
                    admite el work item y, con --docker --aplicar, crea su caja. Con
                    --aplicar corre antes el preflight de credenciales
  preflight (--wi ID | --worktree DIR --config harness.json)
                    chequea que las credenciales de clon, push y tracker sirven hoy
                    (solo lecturas, 15 s por chequeo). Falla con credencial_vencida,
                    credencial_ausente, red_caida o preflight_error
  caja baja --wi ID borra la caja (el worktree queda)
  preparar --wi ID [--sin-preflight]
                    corre el preflight y el setup del harness adentro de la caja (npm ci, etc.)
  paso --wi ID --gate NOMBRE
                    corre un gate para ver el avance; no publica
  publicar --wi ID [--urgente] [--descripcion ARCHIVO]
                    con --urgente: solo los gates del carril urgente y PR en borrador.
                    Sin él corre todos los gates duros y, si dan cero, comenta el work
                    item y abre el PR. Sin --salida ejecutar es un ensayo: no escribe nada
  estado --wi ID    el estado guardado de un work item
  lista [--observar] [--metricas] [--quieta-dias N]
                    todas las cajas: fase, etapa, RAM y CPU. Es lo que lee el panel. Marca las
                    que no tienen actividad hace N días (7) como quietas; no borra nada
  harness --wi ID --config ARCHIVO
                    lleva a una caja viva un cambio de cmd o memMb de sus gates, sin baja y
                    alta. Sin --aplicar muestra la diferencia. El archivo va fuera del worktree
  tiempos           horas de caja (suma), hora reloj (unión) y paralelismo.
                    Una sesión se corta con 30 min sin trabajo. inactiva no cuenta
  latido [--wi ID]  recalcula la etapa mirando los archivos de la rama
  veredicto --wi ID --aprueba|--rechaza --quien NOMBRE [--nota TEXTO]
                    anota la revisión del commit actual, hecha por alguien que no es el autor
  refinar --wi ID --acs ARCHIVO         criterios de la US (y umbrales de carga) que pasa el host
  plan validar --wi ID                  valida .caja/e2e-plan.json contra los criterios
  plan veredicto --wi ID --aprueba|--rechaza --quien NOMBRE [--nota TEXTO]
                    anota la revisión del plan, hecha por alguien que no es su autor
  destrabar --wi ID vuelve a habilitar publicar tras 3 fallos seguidos
  reabrir --wi ID   saca un work item de listo
  cerrar --wi ID    pasa a cerrado un WI (listo o no) cuyo PR se mergeo (lo verifica en el tracker).
                    Con --docker --aplicar, al confirmar el merge quema la caja
  quemar (--wi ID | --cerradas)
                    borra todo lo de una caja cerrada en el nodo: contenedor, worktree, rama
                    local y restos por WI; el estado queda como lápida. Sin --aplicar lista
                    lo que borraría. Se niega si hay algo sin publicar
  enfriar [--wi ID] para las cajas sin actividad real hace --enfriar-min minutos (el worktree
                    queda). Sin --aplicar dice cuáles. Lo corre el timer del nodo
  retomar --wi ID   arranca una caja fría. paso, preparar y publicar lo hacen solos
  migrar --wi ID    pasa una caja del modelo viejo (git worktree con el .git del clon montado)
                    a clon propio: conserva el estado y lo que haya sin commitear, recrea la
                    caja y verifica sus montajes. Sin --docker --aplicar dice lo que haría
  olvidar --wi ID   saca un WI del estado (a olvidados/) y quema la caja; se niega si hay
                    trabajo sin publicar
  conciliar --wi ID deja listo un WI con gates verdes que freno al salir y cuyo PR ya existe
  comentar --wi ID --informe JSON
                    vuelve a dejar el comentario de un publicar
  agente alta --id ID --mandato ARCHIVO | baja --id ID
                    un agente continuo (simulación): vive hasta venceEn y corre de a turnos
                    descartables, sin red. Sin --aplicar solo valida
  agente evento --id ID --clave K --archivo F     encola un evento (hasta 64 KB)
  agente turno --id ID | agente tic               corre un turno, o todos los que tocan;
                    exigen --docker --aplicar
  agente estado --id ID | agente lista | agente auditoria --id ID
  agente frenar --id ID --motivo TEXTO | agente reanudar --id ID --quien NOMBRE
  agente aprobar|rechazar --id ID --accion CLAVE --hash H --quien NOMBRE
  version

Los verbos que crean, borran o publican (caja alta, caja baja, preparar, publicar, quemar,
enfriar, y agente alta, turno, tic y baja) no hacen nada sin --aplicar: muestran lo que harían. paso y los de lectura corren siempre.
--sin-preflight es solo para tests u offline: queda anotado en los eventos del WI.
Con --docker, cada gate pide su memoria (memMb del harness, o el pico aprendido + 30 %, o
--burst-mb) y entra si la memoria REAL disponible del host menos --margen-mb alcanza; si no,
espera en la cola del nodo (boxd avisa "en cola, posición N"). Memoria, red y timeout se
reintentan una vez; el fallo queda legible en el estado (boxd estado / latido).
Las opciones generales pueden ir antes o después del verbo. Con --json sale el objeto completo.
El estado vive en --estado-dir (por defecto $AGENT_BOX_ESTADO o ~/.local/share/agent-box/wi).
Las opciones se pueden fijar en un archivo, una por línea (imagen=node:22, runtime=runc, docker=true):
$AGENT_BOX_CONF, ~/.config/agent-box/boxd.conf o /etc/agent-box/boxd.conf, el primero que exista.

Opciones
`

// cargarConf lee el archivo de opciones, si hay. Lo que se pase por línea de comandos gana.
func cargarConf(fs *flag.FlagSet) error {
	home, _ := os.UserHomeDir()
	for _, p := range []string{os.Getenv("AGENT_BOX_CONF"), home + "/.config/agent-box/boxd.conf", "/etc/agent-box/boxd.conf"} {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		for n, l := range strings.Split(string(b), "\n") {
			l = strings.TrimSpace(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			k, v, ok := strings.Cut(l, "=")
			if !ok || fs.Lookup(strings.TrimSpace(k)) == nil {
				return fmt.Errorf("%s línea %d: opción desconocida %q", p, n+1, l)
			}
			if err := fs.Set(strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)); err != nil {
				return fmt.Errorf("%s línea %d: %v", p, n+1, err)
			}
		}
		return nil
	}
	return nil
}

// globalesAdelante deja que una opción general vaya antes o después del verbo:
// `boxd lista --json` y `boxd --json lista` son lo mismo.
func globalesAdelante(fs *flag.FlagSet, args []string) []string {
	var adelante, resto []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		nombre := strings.TrimLeft(a, "-")
		valor := false
		if j := strings.IndexByte(nombre, '='); j >= 0 {
			nombre, valor = nombre[:j], true
		}
		f := fs.Lookup(nombre)
		if !strings.HasPrefix(a, "-") || a == "--" || f == nil {
			resto = append(resto, a)
			continue
		}
		adelante = append(adelante, a)
		if esBool, ok := f.Value.(interface{ IsBoolFlag() bool }); !valor && !(ok && esBool.IsBoolFlag()) && i+1 < len(args) {
			i++
			adelante = append(adelante, args[i])
		}
	}
	return append(adelante, resto...)
}

// dirEstadoPorDefecto es el mismo lugar donde lo busca el panel.
func dirEstadoPorDefecto() string {
	if d := os.Getenv("AGENT_BOX_ESTADO"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "agent-box-wi"
	}
	return home + "/.local/share/agent-box/wi"
}

func main() {
	os.Exit(Ejecutar(os.Args[1:], os.Stdout, os.Stderr))
}

func Ejecutar(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("boxd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "un objeto JSON en stdout")
	aplicar := fs.Bool("aplicar", false, "correr gates y registrar la salida")
	dir := fs.String("estado-dir", "", "directorio del estado de los work items")
	nodo := fs.String("nodo", "", "nombre de esta máquina, solo para mostrar")
	presupuestoMB := fs.Int("presupuesto-mb", 0, "RAM total para las cajas. 0 (default): la RAM física menos --margen-mb, leída de /proc/meminfo (sin ese archivo, 12288)")
	margenMB := fs.Int("margen-mb", reloj.MargenPorDefectoMB, "memoria que la admisión de gates deja siempre libre en el host")
	gatesParalelos := fs.Int("gates-paralelos", 0, "gates a la vez en este nodo. 0: la mitad de los núcleos")
	pesadoMB := fs.Int("pesado-mb", reloj.PesadoPorDefectoMB, "un gate que pide esto o más espera su turno en la cola del nodo")
	colaMaxMin := fs.Int("cola-max-min", int(reloj.ColaMaxPorDefecto/time.Minute), "minutos máximos de espera en la cola antes de dar el gate por rojo (causa memoria)")
	enfriarMin := fs.Int("enfriar-min", int(reloj.EnfriarPorDefecto/time.Minute), "minutos sin actividad real para que boxd enfriar pare una caja")
	raizWT := fs.String("raiz-worktrees", "", "directorio de los worktrees de las cajas; quemar solo borra hijos directos. Vacío: WORKSPACE/wt de /etc/agent-box/box.env")
	burstMB := fs.Int("burst-mb", 5120, "techo de RAM de una caja mientras corre gates")
	edicionMB := fs.Int("edicion-mb", 1200, "techo de RAM de una caja mientras se edita")
	vivas := fs.String("vivas", "", "cajas vivas id:mb,id:mb para el presupuesto (con --docker se leen solas)")
	conDocker := fs.Bool("docker", false, "crear la caja y correr los gates adentro, con docker")
	imagen := fs.String("imagen", "", "imagen de la caja")
	runtime := fs.String("runtime", "", "runtime de docker: runsc para gVisor, runc para el común. Vacío usa el que tenga docker por defecto")
	cajaCPUs := fs.String("caja-cpus", "", "techo de CPU de cada caja, en núcleos (4 o 3.5). Vacío: los que ve docker menos dos")
	cajaPids := fs.Int("caja-pids", reloj.PidsPorDefecto, "techo de procesos e hilos de cada caja")
	red := fs.String("red", "", "red de docker de la caja")
	dns := fs.String("dns", "", "servidores DNS de la caja, IPs separadas por comas (1.1.1.1,9.9.9.9). boxd escribe el resolv.conf de la caja; hace falta con gVisor en una red propia, donde el resolvedor de docker no responde")
	usuario := fs.String("usuario", "", "usuario que corre los gates adentro de la caja")
	salida := fs.String("salida", "registro", "registro: ensayo, solo anota los comandos. ejecutar: los corre con la CLI del proveedor (az o gh)")
	herramientas := fs.String("herramientas", "", "directorio del host que la caja ve en /opt/caja, solo lectura")
	supEnv := fs.String("supervisor-env", "/etc/agent-box/supervisor.env", "credenciales de escritura, fuera de la caja")
	contClon := fs.String("contenedor-clon", "", "contenedor donde los agentes clonan y hacen fetch: el preflight chequea ahi la credencial del clon, con --usuario. Vacio: en el host, como el dueño del worktree")
	pushComo := fs.String("push-como", "", "usuario que corre git push en publicar (vacio = quien corrio sudo, o el dueño del worktree; actual = el que corre boxd)")
	agentesParalelos := fs.Int("agentes-paralelos", 1, "turnos de agentes a la vez en este nodo")
	avisoCmd := fs.String("aviso-cmd", "", "ejecutable que recibe por stdin cada aviso de un agente, en JSON (sin shell, 10 s de plazo)")
	fs.Bool("version", false, "igual que el verbo version")
	if err := cargarConf(fs); err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if err := fs.Parse(globalesAdelante(fs, args)); err != nil {
		return 2
	}
	fs.Usage = func() { fmt.Fprint(stderr, ayuda); fs.PrintDefaults() }
	rest := fs.Args()
	if v := fs.Lookup("version"); v != nil && v.Value.String() == "true" {
		rest = []string{"version"}
	}
	if len(rest) > 0 && (rest[0] == "ayuda" || rest[0] == "help") {
		fs.SetOutput(stdout)
		fs.Usage()
		return 0
	}
	if len(rest) == 0 {
		fs.Usage()
		return 2
	}
	if rest[0] == "version" {
		return escribir(stdout, *jsonOut, "version", true, map[string]any{"version": version, "contrato": 1, "capacidades": capacidades}, nil)
	}
	if *dir == "" {
		*dir = dirEstadoPorDefecto()
	}
	if *presupuestoMB == 0 {
		*presupuestoMB = presupuestoAuto(*margenMB)
	}
	perfil := reloj.PerfilDe(*edicionMB, *burstMB, *presupuestoMB)
	lista, err := parseVivas(*vivas)
	if err != nil {
		return escribir(stdout, *jsonOut, rest[0], false, nil, err)
	}
	st := reloj.Store{Dir: *dir, Workspace: reloj.WorkspaceDeBoxEnv(rutaBoxEnv)}
	ctx := context.Background()
	ahora := time.Now()
	dk := reloj.Docker{CPUs: *cajaCPUs, Pids: *cajaPids, Avisar: func(s string) { fmt.Fprintln(stderr, "boxd:", s) }}
	nodoCap := &reloj.Nodo{Dir: capDir(*dir), MargenMB: *margenMB, Slots: *gatesParalelos, PesadoMB: *pesadoMB,
		MaxEspera: time.Duration(*colaMaxMin) * time.Minute, PresupuestoMB: perfil.PresupuestoMB}
	// Robustez solo con docker: admisión por memoria real, techo por gate, pico y reintento.
	var rob *reloj.Robustez
	if *conDocker {
		nodoCap.Sensor = dk
		rob = &reloj.Robustez{Nodo: nodoCap, Sensor: dk, Picos: reloj.Picos{Dir: aprendidoDir(*dir)},
			BurstMB: perfil.BurstMB, PisoMB: perfil.EdicionMaxMB, TopeMB: perfil.PresupuestoMB, Reintentar: true,
			Rearrancar: func(ctx context.Context, id string) error { return dk.Arrancar(ctx, id, partirDNS(*dns)) },
			Avisar: func(c *reloj.EnCola) {
				if c != nil {
					fmt.Fprintf(stderr, "boxd: en cola, posición %d (%s)\n", c.Posicion, c.Motivo)
				}
			}}
	}
	dnsLista := partirDNS(*dns)
	calentar := func(id string) error {
		if !*conDocker {
			return nil
		}
		_, err := reloj.Calentar(ctx, st, dk, id, dnsLista, time.Now())
		return err
	}
	// obs mira las cajas sin arrancarlas (apagada = sin datos); obsCal las arranca si hace falta.
	obs := reloj.GitCLI{Store: st, Usuario: *usuario}
	if *conDocker {
		obs.Docker = &dk
	}
	obsCal := obs
	obsCal.Calentar = func(_ context.Context, id string) error { return calentar(id) }
	entregaObs := reloj.Entrega{Store: st, Docker: obs.Docker, Usuario: *usuario}
	quemador := reloj.Quemador{Entrega: &entregaObs, Raiz: raizWorktrees(*raizWT), Workspace: reloj.WorkspaceDeBoxEnv(rutaBoxEnv), Docker: dk,
		Remoto: reloj.LsRemote(*contClon, *usuario, ejecutorPreflight)}
	correrPreflight := func(w reloj.WI) reloj.ResultadoPreflight {
		r := reloj.Preflight{Exec: ejecutorPreflight, EnvFile: *supEnv, PushComo: *pushComo,
			ContenedorClon: *contClon, UsuarioClon: *usuario}.Correr(ctx, w)
		_ = reloj.GuardarPreflight(*dir, r)
		return r
	}
	if *salida == "az" || *salida == "gh" { // nombres viejos
		*salida = "ejecutar"
	}
	if *salida != "registro" && *salida != "ejecutar" {
		return escribir(stdout, *jsonOut, rest[0], false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--salida registro|ejecutar"})
	}

	switch rest[0] {
	case "agente":
		g := agente.Gestor{Dir: *dir, Docker: dk.Bin, Runtime: *runtime, Nodo: *nodoCap, Paralelos: *agentesParalelos, AvisoCmd: *avisoCmd}
		if *conDocker {
			g.Nodo.Sensor = dk
		}
		return verboAgente(ctx, g, *aplicar, *conDocker, rest[1:], stdout, stderr, *jsonOut)
	case "caja":
		if len(rest) >= 2 && rest[1] == "baja" {
			sub := flag.NewFlagSet("baja", flag.ContinueOnError)
			sub.SetOutput(stderr)
			wi := sub.String("wi", "", "")
			if err := sub.Parse(rest[2:]); err != nil {
				return 2
			}
			if !*aplicar || !*conDocker {
				return escribir(stdout, *jsonOut, "caja-baja", true, map[string]any{"codigo": "seco", "caja": "box-" + *wi}, nil)
			}
			if err := dk.Baja(ctx, *wi); err != nil {
				return escribir(stdout, *jsonOut, "caja-baja", false, nil, err)
			}
			return escribir(stdout, *jsonOut, "caja-baja", true, map[string]any{"caja": "box-" + *wi, "borrada": true}, nil)
		}
		if len(rest) < 2 || rest[1] != "alta" {
			return escribir(stdout, *jsonOut, "caja", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "caja alta | caja baja"})
		}
		sub := flag.NewFlagSet("alta", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		wt := sub.String("worktree", "", "")
		cfg := sub.String("config", "", "")
		base := sub.String("baseline", "", "")
		titulo := sub.String("titulo", "", "título del work item, para el PR")
		urgente := sub.Bool("urgente", false, "carril urgente: el PR sale en borrador con los gates cortos (el harness declara urgente)")
		ticket := sub.String("ticket", "", "número del work item, o ninguno; vacío: el número con el que empieza --wi")
		sinPre := sub.Bool("sin-preflight", false, "no chequear credenciales (solo tests u offline; queda en los eventos del WI)")
		remotoAlta := sub.String("remoto", "", "URL https del repo al que se publica, si el harness no la trae (se valida contra el tracker)")
		commitBase := sub.String("commit-base", "", "commit contra el que se mide qué cambió la rama (por defecto, el HEAD del alta)")
		clonAlta := sub.String("clon", "", "el .git del clon del que cuelga el worktree (solo cajas de modelo viejo)")
		if err := sub.Parse(rest[2:]); err != nil {
			return 2
		}
		if err := reloj.ValidarTicket(*ticket); err != nil {
			return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
		}
		if *urgente {
			if _, _, err := reloj.LeerUrgente(*cfg); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
		}
		if !*aplicar {
			spec, err := reloj.PlanCaja(*wi, *wt, perfil)
			if err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
			return escribir(stdout, *jsonOut, "caja-alta", true, map[string]any{"codigo": "seco", "spec": spec}, nil)
		}
		// Una caja nueva no recibe el .git del clon: trabaja sobre un clon propio, y un
		// `git worktree` se convierte. Solo la que ya estaba dada de alta con el modelo viejo
		// conserva ese montaje (su contenedor ya lo tiene) hasta `boxd migrar`.
		comun := ""
		if prev, e := st.Load(*wi); e == nil && prev.Modelo == reloj.ModeloViejo && reloj.Enlazado(*wt) {
			// El clon a montar sale del inventario de boxd (el estado, --clon, o el workspace
			// del nodo) y se verifica que el worktree sea suyo. Nunca del .git del worktree.
			if *clonAlta != "" {
				prev.Clon = *clonAlta
			}
			// Se valida y se monta para el mismo worktree: el del inventario. Repetir el alta
			// de una caja vieja con otro directorio no hereda su permiso de montar un clon.
			if filepath.Clean(prev.Worktree) != filepath.Clean(*wt) {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, &reloj.Error{Codigo: "worktree_distinto", Mensaje: "la caja " + *wi + " es de modelo viejo y su worktree es " + prev.Worktree + ": no se le cambia el directorio. Migrala, o dala de alta de nuevo con un clon propio"})
			}
			var err error
			if comun, err = st.ClonParaMontar(prev); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
		}
		// Un `git worktree` nuevo se pasa a clon propio, después del preflight. Si boxd ya
		// conoce el WI (o su estado no se puede leer) no se toca nada: responde AltaCon.
		convertir := reloj.Enlazado(*wt) && !st.Existe(*wi)
		// Preflight antes de admitir: una credencial rota tiene que frenar acá, no en publicar.
		// Un config roto se informa primero, como lo haría el alta.
		var pre *reloj.ResultadoPreflight
		if !*sinPre {
			if _, err := reloj.PlanCaja(*wi, *wt, perfil); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
			pin, err := reloj.LeerConfig(*cfg)
			if err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
			pin.ID, pin.Worktree = *wi, *wt
			pin.Remoto = *remotoAlta
			r := correrPreflight(pin)
			if !r.OK {
				return escribir(stdout, *jsonOut, "caja-alta", false, map[string]any{"preflight": r}, r.Error())
			}
			pre = &r
		}
		if convertir {
			pin, err := reloj.LeerConfig(*cfg)
			if err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
			pin.ID, pin.Worktree = *wi, *wt
			if *remotoAlta != "" {
				pin.Remoto, pin.RemotoOrigen = *remotoAlta, reloj.RemotoDelOperador
			}
			c := reloj.ClonPropio{Usuario: *usuario}
			if *conDocker {
				c.Contenedor = *contClon
			}
			if err := c.Convertir(ctx, pin); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
		}
		spec, err := reloj.AltaCon(st, *wi, *wt, *cfg, *base, perfil, ahora, reloj.OpcAlta{Titulo: *titulo, Remoto: *remotoAlta, CommitBase: *commitBase, Clon: *clonAlta})
		if err != nil {
			return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
		}
		if err := reloj.FijarTicket(st, *wi, *ticket); err != nil {
			return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
		}
		if *urgente {
			if err := reloj.HacerUrgente(st, *wi, *cfg); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
			}
		}
		if err := reloj.AnotarPreflight(st, *wi, pre, ahora); err != nil {
			return escribir(stdout, *jsonOut, "caja-alta", false, nil, err)
		}
		spec.Imagen, spec.Runtime, spec.Red = *imagen, *runtime, *red
		spec.DNS = dnsLista
		// Un `git worktree` tiene su .git en el clon: sin ese montaje git no anda adentro.
		if *herramientas != "" {
			spec.Montajes = append(spec.Montajes, *herramientas+":/opt/caja:ro")
		}
		if comun != "" {
			spec.Montajes = append(spec.Montajes, comun+":"+comun)
		}
		creada := false
		if *conDocker {
			if err := dk.Crear(ctx, spec); err != nil {
				return escribir(stdout, *jsonOut, "caja-alta", false, map[string]any{"wi": *wi, "spec": spec}, err)
			}
			creada = true
		}
		modelo := reloj.ModeloClon
		if w, e := st.Load(*wi); e == nil {
			modelo = w.Modelo
		}
		return escribir(stdout, *jsonOut, "caja-alta", true, map[string]any{"wi": *wi, "fase": reloj.Admitido, "spec": spec, "creada": creada, "modelo": modelo, "convertido": convertir}, nil)
	case "publicar":
		sub := flag.NewFlagSet("publicar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		descArchivo := sub.String("descripcion", "", "archivo con la descripción del PR")
		urgente := sub.Bool("urgente", false, "solo los gates del carril urgente; el PR sale en borrador")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		desc := ""
		if *descArchivo != "" {
			b, err := os.ReadFile(*descArchivo)
			if err != nil {
				return escribir(stdout, *jsonOut, "publicar", false, nil, &reloj.Error{Codigo: "descripcion", Mensaje: "no se pudo leer el archivo"})
			}
			desc = string(b)
		}
		// Una salida de verdad exige la caja: sin --docker los gates corren en esta máquina,
		// con lo que tenga instalado, y eso no certifica nada. El ensayo sí puede.
		if *salida == "ejecutar" && *aplicar && !*conDocker {
			return escribir(stdout, *jsonOut, "publicar", false, nil, &reloj.Error{Codigo: "sin_docker", Mensaje: "publicar con --salida ejecutar exige --docker: los gates que habilitan el push corren en la caja. Sin --docker solo vale el ensayo (--salida registro)"})
		}
		reg := &reloj.Registro{}
		// Sin --docker no hay caja: Mem queda nil para que el informe no diga
		// que la RAM subió, y los gates corren en el host.
		opt := reloj.Opciones{
			Aplicar: *aplicar,
			Perfil:  perfil,
			Vivas:   lista,
			Runner:  reloj.Bash{},
			Sonda:   reloj.SondaVacia{},
			Salida:  reg,
			Git:     obsCal,
			Ahora:   time.Now,

			Descripcion: desc,
			Ensayo:      *salida == "registro",
			Urgente:     *urgente,
		}
		entrega := reloj.Entrega{Store: st, Usuario: *usuario, Calentar: obsCal.Calentar}
		if *conDocker && *aplicar {
			entrega.Docker = &dk
		}
		opt.Entrega = entrega
		if *conDocker && *aplicar {
			if err := calentar(*wi); err != nil {
				return escribir(stdout, *jsonOut, "publicar", false, nil, err)
			}
			if lista == nil {
				if opt.Vivas, err = dk.Vivas(ctx); err != nil {
					return escribir(stdout, *jsonOut, "publicar", false, nil, err)
				}
			}
			opt.Mem, opt.Sonda = dk, dk
			opt.Runner = reloj.EnCaja{Docker: dk, ID: *wi, Usuario: *usuario}
			opt.Robustez = rob
		}
		if *salida == "ejecutar" {
			opt.Salida = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		inf, err := reloj.Publicar(ctx, st, *wi, opt)
		if err != nil {
			return escribir(stdout, *jsonOut, "publicar", false, nil, err)
		}
		ok := inf.Publico || inf.Codigo == "seco" || inf.Codigo == "ensayo_verde" || inf.Codigo == "borrador_abierto"
		datos := map[string]any{"informe": inf, "argv": reg.Llamadas}
		if !ok && inf.Codigo != "" {
			return escribir(stdout, *jsonOut, "publicar", false, datos, &reloj.Error{Codigo: inf.Codigo, Mensaje: inf.Detalle})
		}
		return escribir(stdout, *jsonOut, "publicar", true, datos, nil)
	case "preparar":
		sub := flag.NewFlagSet("preparar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		sinPre := sub.Bool("sin-preflight", false, "no chequear credenciales (solo tests u offline; queda en los eventos del WI)")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if !*conDocker || !*aplicar {
			return escribir(stdout, *jsonOut, "preparar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "preparar exige --docker --aplicar"})
		}
		if err := calentar(*wi); err != nil {
			return escribir(stdout, *jsonOut, "preparar", false, nil, err)
		}
		vv := lista
		if vv == nil {
			vv, _ = dk.Vivas(ctx)
		}
		var pre reloj.ResultadoPreflight
		inf, err := reloj.Preparar(ctx, st, *wi, reloj.Opciones{
			Perfil: perfil, Vivas: vv, Mem: dk, Git: obsCal, Ahora: time.Now,
			Runner:       reloj.EnCaja{Docker: dk, ID: *wi, Usuario: *usuario},
			SinPreflight: *sinPre,
			Robustez:     rob,
			Preflight:    func(_ context.Context, w reloj.WI) reloj.ResultadoPreflight { pre = correrPreflight(w); return pre },
		})
		if err != nil {
			return escribir(stdout, *jsonOut, "preparar", false, nil, err)
		}
		if reloj.EsCodigoPreflight(inf.Codigo) {
			return escribir(stdout, *jsonOut, "preparar", false, map[string]any{"preflight": pre}, &reloj.Error{Codigo: inf.Codigo, Mensaje: inf.Detalle})
		}
		if inf.Codigo != "" {
			return escribir(stdout, *jsonOut, "preparar", false, inf, &reloj.Error{Codigo: inf.Codigo})
		}
		return escribir(stdout, *jsonOut, "preparar", true, inf, nil)
	case "paso":
		sub := flag.NewFlagSet("paso", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		gate := sub.String("gate", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var corre reloj.Runner = reloj.Bash{}
		var mem reloj.Memoria
		if *conDocker {
			// La caja fría se arranca sola. La RAM la pide el gate a la admisión del nodo
			// (memoria real, cola si no entra) y PasoCon la vuelve al techo de edición al
			// final, bajo la traba del WI: un segundo paso que recibe en_curso no la toca.
			if err := calentar(*wi); err != nil {
				return escribir(stdout, *jsonOut, "paso", false, nil, err)
			}
			corre = reloj.EnCaja{Docker: dk, ID: *wi, Usuario: *usuario}
			mem = dk
		}
		inf, err := reloj.PasoCon(ctx, st, *wi, *gate, corre, obsCal, ahora, rob, mem)
		if err != nil {
			return escribir(stdout, *jsonOut, "paso", false, nil, err)
		}
		// Un gate rojo es un paso que no pasó: lo dice la salida y lo dice el código de retorno.
		if inf.Codigo == "" && len(inf.Gates) == 1 && inf.Gates[0].Exit != 0 && !inf.Gates[0].Preexisting {
			inf.Codigo = "gate_rojo"
		}
		if inf.Codigo != "" {
			return escribir(stdout, *jsonOut, "paso", false, inf, &reloj.Error{Codigo: inf.Codigo, Mensaje: inf.Detalle})
		}
		return escribir(stdout, *jsonOut, "paso", true, inf, nil)
	case "destrabar":
		sub := flag.NewFlagSet("destrabar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		w, err := reloj.Destrabar(st, *wi, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "destrabar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "destrabar", true, w, nil)
	case "comentar":
		// Vuelve a dejar el comentario del reloj a partir del JSON de un publicar.
		sub := flag.NewFlagSet("comentar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		informe := sub.String("informe", "", "salida --json de un publicar")
		descArchivo := sub.String("descripcion", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var previo struct {
			Datos struct {
				Informe reloj.Informe `json:"informe"`
			} `json:"datos"`
		}
		b, err := os.ReadFile(*informe)
		if err != nil || json.Unmarshal(b, &previo) != nil {
			return escribir(stdout, *jsonOut, "comentar", false, nil, &reloj.Error{Codigo: "informe", Mensaje: "no se pudo leer el informe"})
		}
		desc, _ := os.ReadFile(*descArchivo)
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "ejecutar" {
			sal = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		htmlTxt, err := reloj.Comentar(ctx, st, *wi, previo.Datos.Informe, reloj.Opciones{Git: obs, Descripcion: string(desc), Salida: sal})
		if err != nil {
			return escribir(stdout, *jsonOut, "comentar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "comentar", true, map[string]any{"html": htmlTxt, "enviado": *salida == "ejecutar"}, nil)
	case "veredicto":
		// La revisión de alguien que no es el autor. Vale para el commit actual del worktree.
		sub := flag.NewFlagSet("veredicto", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		aprueba := sub.Bool("aprueba", false, "")
		rechaza := sub.Bool("rechaza", false, "")
		quien := sub.String("quien", "", "quién revisó")
		nota := sub.String("nota", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if *aprueba == *rechaza {
			return escribir(stdout, *jsonOut, "veredicto", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--aprueba o --rechaza"})
		}
		w, err := reloj.AnotarVeredicto(ctx, st, obsCal, *wi, *aprueba, *quien, *nota, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "veredicto", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "veredicto", true, w, nil)
	case "refinar":
		sub := flag.NewFlagSet("refinar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		acs := sub.String("acs", "", `archivo {"acs": ["AC1: ..."], "carga": {...}}`)
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		w, err := reloj.Refinar(st, *wi, *acs, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "refinar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "refinar", true, w, nil)
	case "plan":
		if len(rest) < 2 || (rest[1] != "validar" && rest[1] != "veredicto") {
			return escribir(stdout, *jsonOut, "plan", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "plan validar | plan veredicto"})
		}
		sub := flag.NewFlagSet("plan "+rest[1], flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		aprueba := sub.Bool("aprueba", false, "")
		rechaza := sub.Bool("rechaza", false, "")
		quien := sub.String("quien", "", "quién revisó")
		nota := sub.String("nota", "", "")
		if err := sub.Parse(rest[2:]); err != nil {
			return 2
		}
		if rest[1] == "validar" {
			w, problemas, err := reloj.ValidarPlan(st, *wi, ahora)
			if err != nil {
				return escribir(stdout, *jsonOut, "plan-validar", false, map[string]any{"problemas": problemas}, err)
			}
			return escribir(stdout, *jsonOut, "plan-validar", true, w, nil)
		}
		if *aprueba == *rechaza {
			return escribir(stdout, *jsonOut, "plan-veredicto", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--aprueba o --rechaza"})
		}
		w, err := reloj.AnotarPlanVeredicto(st, *wi, *aprueba, *quien, *nota, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "plan-veredicto", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "plan-veredicto", true, w, nil)
	case "cerrar":
		sub := flag.NewFlagSet("cerrar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		ramaDada := sub.String("rama", "", "rama del PR, si el estado no la tiene")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "ejecutar" {
			sal = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		w, url, err := reloj.Cerrar(ctx, st, *wi, sal, obs, *aplicar, ahora, *ramaDada)
		if err != nil {
			return escribir(stdout, *jsonOut, "cerrar", false, nil, err)
		}
		datos := map[string]any{"fase": w.Fase, "pr": url, "rama": w.Rama, "aplicado": *aplicar}
		// Confirmado el merge, la caja se quema: en el nodo no queda nada del trabajo.
		if *aplicar && *conDocker && w.Fase == reloj.Cerrado {
			plan, err := quemador.Quemar(ctx, st, *wi, true, false)
			datos["quema"] = plan
			if err != nil {
				datos["quemaError"] = map[string]string{"codigo": codigoDe(err), "mensaje": err.Error()}
			}
		}
		return escribir(stdout, *jsonOut, "cerrar", true, datos, nil)
	case "olvidar":
		sub := flag.NewFlagSet("olvidar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		viva := false
		// Olvidar también quema: si hay trabajo sin publicar, se niega y no mueve nada.
		var plan *reloj.PlanQuema
		if *conDocker && quemador.Raiz != "" {
			p, err := quemador.Quemar(ctx, st, *wi, *aplicar, true)
			if err != nil && codigoDe(err) != "ya_quemada" {
				return escribir(stdout, *jsonOut, "olvidar", false, map[string]any{"quema": p}, err)
			}
			plan = &p
		}
		if *conDocker {
			vv, err := dk.Vivas(ctx)
			if err != nil {
				return escribir(stdout, *jsonOut, "olvidar", false, nil, &reloj.Error{Codigo: "docker", Mensaje: "no pude listar las cajas vivas"})
			}
			for _, v := range vv {
				viva = viva || v.ID == *wi
			}
		}
		dest, err := reloj.Olvidar(st, *wi, viva, *aplicar)
		if err != nil {
			return escribir(stdout, *jsonOut, "olvidar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "olvidar", true, map[string]any{"movidoA": dest, "aplicado": *aplicar, "quema": plan}, nil)
	case "conciliar":
		sub := flag.NewFlagSet("conciliar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "ejecutar" {
			sal = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		w, url, err := reloj.Conciliar(ctx, st, *wi, sal, obs, *aplicar, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "conciliar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "conciliar", true, map[string]any{"fase": w.Fase, "pr": url, "aplicado": *aplicar}, nil)
	case "reabrir":
		sub := flag.NewFlagSet("reabrir", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		w, err := reloj.Reabrir(st, *wi, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "reabrir", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "reabrir", true, w, nil)
	case "estado":
		sub := flag.NewFlagSet("estado", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		w, err := st.Load(*wi)
		if err != nil {
			return escribir(stdout, *jsonOut, "estado", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "estado", true, w, nil)
	case "latido":
		// Sin --wi observa todos. Es lo que corre el timer del nodo.
		sub := flag.NewFlagSet("latido", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if *wi != "" {
			w, err := reloj.Latido(ctx, st, obs, *wi, ahora)
			if err != nil {
				return escribir(stdout, *jsonOut, "latido", false, nil, err)
			}
			w.Cola = nodoCap.PosicionEnCola(w.ID)
			return escribir(stdout, *jsonOut, "latido", true, w, nil)
		}
		cajas := conCola(nodoCap, listar(ctx, st, obs, true, ahora))
		return escribir(stdout, *jsonOut, "latido", true, map[string]any{"cajas": cajas, "preflight": reloj.UltimoPreflight(*dir),
			"capacidad": nodoCap.Foto(ctx)}, nil)
	case "preflight":
		sub := flag.NewFlagSet("preflight", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "work item ya admitido")
		wt := sub.String("worktree", "", "worktree, para chequear antes del alta")
		cfg := sub.String("config", "", "harness, con --worktree")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var w reloj.WI
		switch {
		case *wt != "" && *cfg != "":
			pin, err := reloj.LeerConfig(*cfg)
			if err != nil {
				return escribir(stdout, *jsonOut, "preflight", false, nil, err)
			}
			w = pin
			w.ID, w.Worktree = *wi, *wt
		case *wi != "":
			if w, err = st.Load(*wi); err != nil {
				return escribir(stdout, *jsonOut, "preflight", false, nil, err)
			}
		default:
			return escribir(stdout, *jsonOut, "preflight", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "preflight --wi ID, o --worktree DIR --config harness.json"})
		}
		r := correrPreflight(w)
		if !r.OK {
			return escribir(stdout, *jsonOut, "preflight", false, r, r.Error())
		}
		return escribir(stdout, *jsonOut, "preflight", true, r, nil)
	case "lista":
		// Una sola llamada para el panel. Con --observar refresca la etapa antes.
		sub := flag.NewFlagSet("lista", flag.ContinueOnError)
		sub.SetOutput(stderr)
		observar := sub.Bool("observar", false, "recalcular la etapa de cada caja antes de listar")
		metricas := sub.Bool("metricas", false, "sumar RAM y CPU de cada caja viva y el presupuesto del nodo")
		quietaDias := sub.Int("quieta-dias", QuietaDiasPorDefecto, "marcar las cajas sin actividad hace N días o más (0: no marcar). No borra nada")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		cajas := conQuietas(conCola(nodoCap, listar(ctx, st, obs, *observar, ahora)), *quietaDias, ahora)
		if !*metricas {
			return escribir(stdout, *jsonOut, "lista", true, map[string]any{"cajas": cajas}, nil)
		}
		// Un docker stats para todas: es lo caro (unos 2 s), por eso es opcional.
		m := dk.Metricas(ctx)
		type conMetrica struct {
			reloj.WI
			Metricas *reloj.Metrica `json:"metricas,omitempty"`
		}
		filas := make([]conMetrica, len(cajas))
		techos := 0
		for i, c := range cajas {
			filas[i].WI = c
			if x, ok := m[c.ID]; ok {
				x := x
				filas[i].Metricas = &x
				techos += x.TechoMB
			}
		}
		host, _ := os.Hostname()
		return escribir(stdout, *jsonOut, "lista", true, map[string]any{"cajas": filas, "nodo": map[string]any{
			"host": host, "perfil": *nodo, "presupuestoMb": perfil.PresupuestoMB, "burstMb": perfil.BurstMB,
			"vivas": len(m), "techosMb": techos, "capacidad": nodoCap.Foto(ctx),
		}}, nil)
	case "migrar":
		// Pasa una caja del modelo viejo al de clon propio sin perder estado ni trabajo.
		sub := flag.NewFlagSet("migrar", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		resuelta := sub.Bool("resuelta", false, "una persona ya arregló a mano una migración rota: saca la marca del estado")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if *resuelta {
			w, err := reloj.ResolverMigracion(st, *wi, time.Now())
			if err != nil {
				return escribir(stdout, *jsonOut, "migrar", false, nil, err)
			}
			return escribir(stdout, *jsonOut, "migrar", true, w, nil)
		}
		mig := reloj.Migracion{Ahora: time.Now, DNS: dnsLista, Entrega: reloj.Entrega{Store: st, Docker: obs.Docker, Usuario: *usuario}}
		if *conDocker && *aplicar {
			mig.Docker = dk
			mig.Spec = func(w reloj.WI) (reloj.Spec, error) {
				spec, err := reloj.PlanCaja(w.ID, w.Worktree, perfil)
				if err != nil {
					return spec, err
				}
				spec.Imagen, spec.Runtime, spec.Red, spec.DNS = *imagen, *runtime, *red, dnsLista
				if *herramientas != "" {
					spec.Montajes = append(spec.Montajes, *herramientas+":/opt/caja:ro")
				}
				return spec, nil
			}
		}
		res, err := mig.Migrar(ctx, st, *wi, *aplicar && *conDocker)
		if err != nil {
			return escribir(stdout, *jsonOut, "migrar", false, res, err)
		}
		return escribir(stdout, *jsonOut, "migrar", true, res, nil)
	case "harness":
		return verboHarness(st, *aplicar, rest[1:], stdout, stderr, *jsonOut)
	case "tiempos":
		sub := flag.NewFlagSet("tiempos", flag.ContinueOnError)
		sub.SetOutput(stderr)
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		todos, err := st.Lista()
		if err != nil {
			return escribir(stdout, *jsonOut, "tiempos", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "tiempos", true, reloj.Medir(todos), nil)
	case "retomar":
		return verboRetomar(ctx, st, dk, *conDocker, dnsLista, rest[1:], stdout, stderr, *jsonOut)
	case "enfriar":
		return verboEnfriar(ctx, st, obs, dk, nodoCap, *conDocker, *aplicar, *enfriarMin, *contClon, rest[1:], stdout, stderr, *jsonOut)
	case "quemar":
		return verboQuemar(ctx, st, quemador, *conDocker, *aplicar, rest[1:], stdout, stderr, *jsonOut)
	default:
		return escribir(stdout, *jsonOut, rest[0], false, nil, &reloj.Error{Codigo: "uso", Mensaje: rest[0]})
	}
}

// listar devuelve los WI. Con observar, corre el latido de todos en paralelo:
// un git status por worktree, sin esperar uno al otro.
func listar(ctx context.Context, st reloj.Store, obs reloj.GitCLI, observar bool, ahora time.Time) []reloj.WI {
	todos, _ := st.Lista()
	if !observar {
		if todos == nil {
			return []reloj.WI{}
		}
		return todos
	}
	out := make([]reloj.WI, len(todos))
	var wg sync.WaitGroup
	for i := range todos {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			w, err := reloj.Latido(ctx, st, obs, todos[i].ID, ahora)
			if err != nil {
				w = todos[i]
			}
			out[i] = w
		}(i)
	}
	wg.Wait()
	return out
}

func parseVivas(s string) ([]reloj.CajaViva, error) {
	if s == "" {
		return nil, nil
	}
	var out []reloj.CajaViva
	for _, parte := range strings.Split(s, ",") {
		id, mb, ok := strings.Cut(parte, ":")
		if !ok {
			return nil, &reloj.Error{Codigo: "vivas", Mensaje: parte}
		}
		n, err := strconv.Atoi(mb)
		if err != nil {
			return nil, &reloj.Error{Codigo: "vivas", Mensaje: parte}
		}
		out = append(out, reloj.CajaViva{ID: id, MaxMB: n})
	}
	return out, nil
}

func escribir(stdout io.Writer, jsonOut bool, op string, ok bool, datos any, err error) int {
	codigo := 0
	if !ok {
		codigo = 3
	}
	if !jsonOut {
		cod, msj := "", ""
		if er, si := err.(*reloj.Error); si {
			cod, msj = er.Codigo, er.Mensaje
		} else if err != nil {
			cod, codigo = err.Error(), 1
		}
		humano(stdout, op, ok, datos, cod, msj)
		return codigo
	}
	resp := map[string]any{"contrato": 1, "ok": ok, "operacion": op, "datos": datos}
	if err != nil {
		if er, si := err.(*reloj.Error); si {
			resp["error"] = map[string]string{"codigo": er.Codigo, "mensaje": er.Mensaje}
		} else {
			resp["error"] = map[string]string{"codigo": "interno", "mensaje": err.Error()}
			codigo = 1
		}
	}
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(resp)
	return codigo
}
