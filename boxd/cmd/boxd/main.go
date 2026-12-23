// Command boxd es el reloj del host: crea la caja de un work item, corre sus gates desde afuera
// y publica el PR solo con evidencia. Sin --apply no corre gates ni arma el PR; con
// --output record (el default) anota los comandos del tracker sin ejecutarlos, y con
// --output execute los corre con la CLI del proveedor (az o gh).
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

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// version se pisa al compilar: go build -ldflags "-X main.version=v0.1.0".
var version = "dev"

// ejecutorPreflight corre los comandos del preflight. Los tests lo cambian por uno falso.
var ejecutorPreflight reloj.Ejecutor = reloj.EjecutorReal

const ayuda = `boxd: the agent-box clock. One box per work item; the PR only goes out if the
gates exit zero when boxd runs them, not the agent.

  boxd [options] <command> [command options]

Commands
  box create --wi ID --worktree DIR --config harness.json [--title T]
             [--ticket N|none] [--urgent] [--skip-preflight] [--remote URL]
             [--base-commit SHA] [--clone DIR/.git] [--baseline FILE]
                    admits the work item and, with --docker --apply, creates its box. With
                    --apply it runs the credential preflight first
  preflight (--wi ID | --worktree DIR --config harness.json)
                    checks that the clone, push and tracker credentials work today
                    (reads only, 15 s per check). Fails with credencial_vencida,
                    credencial_ausente, red_caida or preflight_error
  box remove --wi ID
                    removes the box (the worktree stays)
  prepare --wi ID [--skip-preflight]
                    runs the preflight and the harness setup inside the box (npm ci, etc.)
  step --wi ID --gate NAME
                    runs one gate to check progress; publishes nothing
  publish --wi ID [--urgent] [--description FILE]
                    with --urgent: only the urgent lane gates, and a draft PR.
                    Without it runs every hard gate and, if they exit zero, comments on the
                    work item and opens the PR. Without --output execute it is a dry run:
                    it writes nothing
  status --wi ID    the saved state of a work item
  list [--observe] [--metrics] [--idle-days N]
                    every box: phase, stage, RAM and CPU. It is what the panel reads. Marks
                    boxes with no activity for N days (7) as idle; removes nothing
  harness --wi ID --config FILE
                    brings a change in cmd or memMb of the gates to a live box, without
                    removing and creating it. Without --apply shows the difference. The file
                    lives outside the worktree
  times             box hours (sum), wall clock hours (union) and parallelism.
                    A session ends after 30 min without work. inactiva does not count
  heartbeat [--wi ID]
                    recomputes the stage by looking at the branch files
  verdict --wi ID --approve|--reject --by NAME [--note TEXT]
                    records the review of the current commit, done by someone other than
                    the author
  refine --wi ID --acceptance FILE
                    acceptance criteria of the story (and load thresholds) passed by the host
  plan validate --wi ID
                    validates .caja/e2e-plan.json against the criteria
  plan verdict --wi ID --approve|--reject --by NAME [--note TEXT]
                    records the review of the plan, done by someone other than its author
  unblock --wi ID   allows publish again after 3 failures in a row
  reopen --wi ID    takes a work item out of listo
  close --wi ID [--branch NAME]
                    moves to cerrado a WI (listo or not) whose PR was merged (checked in the
                    tracker). With --docker --apply, confirming the merge burns the box
  burn (--wi ID | --closed)
                    removes everything of a closed box on the node: container, worktree,
                    local branch and per-WI leftovers; the state stays as a tombstone.
                    Without --apply lists what it would remove. Refuses if anything is
                    unpublished
  cool [--wi ID]    stops boxes with no real activity for --cool-min minutes (the worktree
                    stays). Without --apply says which ones. The node timer runs it
  resume --wi ID    starts a cold box. step, prepare and publish do it on their own
  migrate --wi ID [--resolved]
                    moves a box of the old model (git worktree with the clone's .git mounted)
                    to its own clone: keeps the state and uncommitted work, recreates the
                    box and checks its mounts. Without --docker --apply says what it would do
  forget --wi ID    takes a WI out of the state (into olvidados/) and burns the box;
                    refuses if there is unpublished work
  reconcile --wi ID marks as listo a WI with green gates that stopped on the way out and
                    whose PR already exists
  comment --wi ID --report JSON [--description FILE]
                    posts the comment of a publish again
  reserve --id ID --mem-mb N --status-file PATH -- CMD [ARGS...]
                    runs CMD on the host while holding N MB of the node's admission budget.
                    Never waits: with no room CMD does not run (exit 75)
  version

Commands that create, remove or publish (box create, box remove, prepare, publish, burn,
cool) do nothing without --apply: they show what they would do. step and the read commands
always run. --skip-preflight is only for tests or offline use: it is recorded in the WI events.
With --docker, each gate asks for its memory (memMb of the harness, or the learned peak + 30 %,
or --burst-mb) and is admitted if the host's REAL available memory minus --margin-mb is enough;
otherwise it waits in the node queue (boxd reports "queued, position N"). Memory, network and
timeout are retried once; the failure stays readable in the state (boxd status / heartbeat).
Global options can go before or after the command. With --json the full object is printed.
The state lives in --state-dir (default $AGENT_BOX_ESTADO or ~/.local/share/agent-box/wi).
Options can be set in a file, one per line (image=node:22, runtime=runc, docker=true):
$AGENT_BOX_CONF, ~/.config/agent-box/boxd.conf or /etc/agent-box/boxd.conf, the first one found.

Options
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
				return fmt.Errorf("%s line %d: unknown option %q", p, n+1, l)
			}
			if err := fs.Set(strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)); err != nil {
				return fmt.Errorf("%s line %d: %v", p, n+1, err)
			}
		}
		return nil
	}
	return nil
}

// globalesAdelante deja que una opción general vaya antes o después del verbo:
// `boxd list --json` y `boxd --json list` son lo mismo.
func globalesAdelante(fs *flag.FlagSet, args []string) []string {
	var adelante, resto []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" { // what follows belongs to another command
			resto = append(resto, args[i:]...)
			break
		}
		nombre := strings.TrimLeft(a, "-")
		valor := false
		if j := strings.IndexByte(nombre, '='); j >= 0 {
			nombre, valor = nombre[:j], true
		}
		f := fs.Lookup(nombre)
		if !strings.HasPrefix(a, "-") || f == nil {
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
	voidStatus(args)
	fs := flag.NewFlagSet("boxd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "one JSON object on stdout")
	aplicar := fs.Bool("apply", false, "run gates and record the output")
	dir := fs.String("state-dir", "", "directory of the work item state")
	nodo := fs.String("node", "", "name of this machine, for display only")
	presupuestoMB := fs.Int("budget-mb", 0, "total RAM for boxes. 0 (default): physical RAM minus --margin-mb, read from /proc/meminfo (12288 without that file)")
	margenMB := fs.Int("margin-mb", reloj.MargenPorDefectoMB, "memory that gate admission always leaves free on the host")
	gatesParalelos := fs.Int("parallel-gates", 0, "gates at once on this node. 0: half the cores")
	pesadoMB := fs.Int("heavy-mb", reloj.PesadoPorDefectoMB, "a gate asking for this much or more waits its turn in the node queue")
	colaMaxMin := fs.Int("queue-max-min", int(reloj.ColaMaxPorDefecto/time.Minute), "maximum minutes waiting in the queue before the gate fails (cause memoria)")
	enfriarMin := fs.Int("cool-min", int(reloj.EnfriarPorDefecto/time.Minute), "minutes without real activity before boxd cool stops a box")
	raizWT := fs.String("worktrees-root", "", "directory of the box worktrees; burn only removes direct children. Empty: WORKSPACE/wt from /etc/agent-box/box.env")
	burstMB := fs.Int("burst-mb", 5120, "RAM ceiling of a box while it runs gates")
	edicionMB := fs.Int("edit-mb", 1200, "RAM ceiling of a box while it is being edited")
	vivas := fs.String("live", "", "live boxes id:mb,id:mb for the budget (read automatically with --docker)")
	conDocker := fs.Bool("docker", false, "create the box and run the gates inside it, with docker")
	imagen := fs.String("image", "", "box image")
	runtime := fs.String("runtime", "", "docker runtime: runsc for gVisor, runc for the regular one. Empty uses docker's default")
	cajaCPUs := fs.String("box-cpus", "", "CPU ceiling of each box, in cores (4 or 3.5). Empty: what docker sees minus two")
	cajaPids := fs.Int("box-pids", reloj.PidsPorDefecto, "ceiling of processes and threads of each box")
	red := fs.String("network", "", "docker network of the box")
	dns := fs.String("dns", "", "DNS servers of the box, comma separated IPs (1.1.1.1,9.9.9.9). boxd writes the box resolv.conf; needed with gVisor on a custom network, where the docker resolver does not answer")
	usuario := fs.String("user", "", "user that runs the gates inside the box")
	salida := fs.String("output", "record", "record: dry run, only writes down the commands. execute: runs them with the provider CLI (az or gh)")
	herramientas := fs.String("tools", "", "host directory the box sees at /opt/caja, read only")
	supEnv := fs.String("supervisor-env", "/etc/agent-box/supervisor.env", "write credentials, outside the box")
	contClon := fs.String("clone-container", "", "container where the agents clone and fetch: the preflight checks the clone credential there, with --user. Empty: on the host, as the worktree owner")
	pushComo := fs.String("push-as", "", "user that runs git push in publish (empty = whoever ran sudo, or the worktree owner; current = the one running boxd)")
	fs.Bool("version", false, "same as the version command")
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
	if len(rest) > 0 && rest[0] == "help" {
		fs.SetOutput(stdout)
		fs.Usage()
		return 0
	}
	if len(rest) == 0 {
		fs.Usage()
		return 2
	}
	cmdOut := stdout
	if rest[0] == "reserve" { // stdout belongs to CMD, even when boxd fails before running it
		stdout = stderr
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
		return escribir(stdout, *jsonOut, operationName(rest), false, nil, err)
	}
	st := reloj.Store{Dir: *dir, Workspace: reloj.WorkspaceDeBoxEnv(rutaBoxEnv)}
	if *pushComo == "actual" { // the old value for "current"; reloj would take it as a user name
		return escribir(stdout, *jsonOut, operationName(rest), false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--push-as USER|current"})
	}
	ctx := context.Background()
	switch rest[0] {
	case "step", "publish", "prepare":
		var stop func()
		ctx, stop = untilTold(ctx)
		defer stop()
	}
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
					fmt.Fprintf(stderr, "boxd: queued, position %d (%s)\n", c.Posicion, c.Motivo)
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
	if *salida != "record" && *salida != "execute" {
		return escribir(stdout, *jsonOut, operationName(rest), false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--output record|execute"})
	}

	switch rest[0] {
	case "reserve":
		nodoCap.Mem = nodeMemory
		return runReserve(ctx, *nodoCap, rest[1:], cmdOut, stderr)
	case "box":
		if len(rest) >= 2 && rest[1] == "remove" {
			sub := flag.NewFlagSet("box remove", flag.ContinueOnError)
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
		if len(rest) < 2 || rest[1] != "create" {
			return escribir(stdout, *jsonOut, "caja", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "box create | box remove"})
		}
		sub := flag.NewFlagSet("box create", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		wt := sub.String("worktree", "", "")
		cfg := sub.String("config", "", "")
		base := sub.String("baseline", "", "")
		titulo := sub.String("title", "", "work item title, for the PR")
		urgente := sub.Bool("urgent", false, "urgent lane: the PR goes out as a draft with the short gates (the harness declares urgente)")
		ticket := sub.String("ticket", "", "work item number, or none; empty: the number --wi starts with")
		sinPre := sub.Bool("skip-preflight", false, "do not check credentials (tests or offline only; recorded in the WI events)")
		remotoAlta := sub.String("remote", "", "https URL of the repo to publish to, if the harness does not have it (checked against the tracker)")
		commitBase := sub.String("base-commit", "", "commit the branch changes are measured against (default: HEAD at box create)")
		clonAlta := sub.String("clone", "", "the .git of the clone the worktree hangs from (old model boxes only)")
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
		// conserva ese montaje (su contenedor ya lo tiene) hasta `boxd migrate`.
		comun := ""
		if prev, e := st.Load(*wi); e == nil && prev.Modelo == reloj.ModeloViejo && reloj.Enlazado(*wt) {
			// El clon a montar sale del inventario de boxd (el estado, --clone, o el workspace
			// del nodo) y se verifica que el worktree sea suyo. Nunca del .git del worktree.
			if *clonAlta != "" {
				prev.Clon = *clonAlta
			}
			// Se valida y se monta para el mismo worktree: el del inventario. Repetir el alta
			// de una caja vieja con otro directorio no hereda su permiso de montar un clon.
			if filepath.Clean(prev.Worktree) != filepath.Clean(*wt) {
				return escribir(stdout, *jsonOut, "caja-alta", false, nil, &reloj.Error{Codigo: "worktree_distinto", Mensaje: "box " + *wi + " is of the old model and its worktree is " + prev.Worktree + ": its directory cannot change. Migrate it, or create it again with its own clone"})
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
	case "publish":
		sub := flag.NewFlagSet("publish", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		descArchivo := sub.String("description", "", "file with the PR description")
		urgente := sub.Bool("urgent", false, "only the urgent lane gates; the PR goes out as a draft")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		desc := ""
		if *descArchivo != "" {
			b, err := os.ReadFile(*descArchivo)
			if err != nil {
				return escribir(stdout, *jsonOut, "publicar", false, nil, &reloj.Error{Codigo: "descripcion", Mensaje: "could not read the file"})
			}
			desc = string(b)
		}
		// Una salida de verdad exige la caja: sin --docker los gates corren en esta máquina,
		// con lo que tenga instalado, y eso no certifica nada. El ensayo sí puede.
		if *salida == "execute" && *aplicar && !*conDocker {
			return escribir(stdout, *jsonOut, "publicar", false, nil, &reloj.Error{Codigo: "sin_docker", Mensaje: "publish with --output execute requires --docker: the gates that allow the push run in the box. Without --docker only the dry run works (--output record)"})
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
			Ensayo:      *salida == "record",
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
		if *salida == "execute" {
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
	case "prepare":
		sub := flag.NewFlagSet("prepare", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		sinPre := sub.Bool("skip-preflight", false, "do not check credentials (tests or offline only; recorded in the WI events)")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if !*conDocker || !*aplicar {
			return escribir(stdout, *jsonOut, "preparar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "prepare requires --docker --apply"})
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
	case "step":
		sub := flag.NewFlagSet("step", flag.ContinueOnError)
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
	case "unblock":
		sub := flag.NewFlagSet("unblock", flag.ContinueOnError)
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
	case "comment":
		// Vuelve a dejar el comentario del reloj a partir del JSON de un publicar.
		sub := flag.NewFlagSet("comment", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		informe := sub.String("report", "", "--json output of a publish")
		descArchivo := sub.String("description", "", "")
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
			return escribir(stdout, *jsonOut, "comentar", false, nil, &reloj.Error{Codigo: "informe", Mensaje: "could not read the report"})
		}
		desc, _ := os.ReadFile(*descArchivo)
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "execute" {
			sal = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		htmlTxt, err := reloj.Comentar(ctx, st, *wi, previo.Datos.Informe, reloj.Opciones{Git: obs, Descripcion: string(desc), Salida: sal})
		if err != nil {
			return escribir(stdout, *jsonOut, "comentar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "comentar", true, map[string]any{"html": htmlTxt, "enviado": *salida == "execute"}, nil)
	case "verdict":
		// La revisión de alguien que no es el autor. Vale para el commit actual del worktree.
		sub := flag.NewFlagSet("verdict", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		aprueba := sub.Bool("approve", false, "")
		rechaza := sub.Bool("reject", false, "")
		quien := sub.String("by", "", "who reviewed")
		nota := sub.String("note", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		if *aprueba == *rechaza {
			return escribir(stdout, *jsonOut, "veredicto", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--approve or --reject"})
		}
		w, err := reloj.AnotarVeredicto(ctx, st, obsCal, *wi, *aprueba, *quien, *nota, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "veredicto", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "veredicto", true, w, nil)
	case "refine":
		sub := flag.NewFlagSet("refine", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		acs := sub.String("acceptance", "", `file {"acs": ["AC1: ..."], "carga": {...}}`)
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		w, err := reloj.Refinar(st, *wi, *acs, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "refinar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "refinar", true, w, nil)
	case "plan":
		if len(rest) < 2 || (rest[1] != "validate" && rest[1] != "verdict") {
			return escribir(stdout, *jsonOut, "plan", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "plan validate | plan verdict"})
		}
		sub := flag.NewFlagSet("plan "+rest[1], flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		aprueba := sub.Bool("approve", false, "")
		rechaza := sub.Bool("reject", false, "")
		quien := sub.String("by", "", "who reviewed")
		nota := sub.String("note", "", "")
		if err := sub.Parse(rest[2:]); err != nil {
			return 2
		}
		if rest[1] == "validate" {
			w, problemas, err := reloj.ValidarPlan(st, *wi, ahora)
			if err != nil {
				return escribir(stdout, *jsonOut, "plan-validar", false, map[string]any{"problemas": problemas}, err)
			}
			return escribir(stdout, *jsonOut, "plan-validar", true, w, nil)
		}
		if *aprueba == *rechaza {
			return escribir(stdout, *jsonOut, "plan-veredicto", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "--approve or --reject"})
		}
		w, err := reloj.AnotarPlanVeredicto(st, *wi, *aprueba, *quien, *nota, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "plan-veredicto", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "plan-veredicto", true, w, nil)
	case "close":
		sub := flag.NewFlagSet("close", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		ramaDada := sub.String("branch", "", "PR branch, if the state does not have it")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "execute" {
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
	case "forget":
		sub := flag.NewFlagSet("forget", flag.ContinueOnError)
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
				return escribir(stdout, *jsonOut, "olvidar", false, nil, &reloj.Error{Codigo: "docker", Mensaje: "could not list the live boxes"})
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
	case "reconcile":
		sub := flag.NewFlagSet("reconcile", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		var sal reloj.Salida = &reloj.Registro{}
		if *salida == "execute" {
			sal = reloj.SalidaAz{EnvFile: *supEnv, PushComo: *pushComo}
		}
		w, url, err := reloj.Conciliar(ctx, st, *wi, sal, obs, *aplicar, ahora)
		if err != nil {
			return escribir(stdout, *jsonOut, "conciliar", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "conciliar", true, map[string]any{"fase": w.Fase, "pr": url, "aplicado": *aplicar}, nil)
	case "reopen":
		sub := flag.NewFlagSet("reopen", flag.ContinueOnError)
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
	case "status":
		sub := flag.NewFlagSet("status", flag.ContinueOnError)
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
	case "heartbeat":
		// Sin --wi observa todos. Es lo que corre el timer del nodo.
		sub := flag.NewFlagSet("heartbeat", flag.ContinueOnError)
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
		wi := sub.String("wi", "", "work item already admitted")
		wt := sub.String("worktree", "", "worktree, to check before box create")
		cfg := sub.String("config", "", "harness, with --worktree")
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
			return escribir(stdout, *jsonOut, "preflight", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "preflight --wi ID, or --worktree DIR --config harness.json"})
		}
		r := correrPreflight(w)
		if !r.OK {
			return escribir(stdout, *jsonOut, "preflight", false, r, r.Error())
		}
		return escribir(stdout, *jsonOut, "preflight", true, r, nil)
	case "list":
		// Una sola llamada para el panel. Con --observe refresca la etapa antes.
		sub := flag.NewFlagSet("list", flag.ContinueOnError)
		sub.SetOutput(stderr)
		observar := sub.Bool("observe", false, "recompute the stage of each box before listing")
		metricas := sub.Bool("metrics", false, "add RAM and CPU of each live box and the node budget")
		quietaDias := sub.Int("idle-days", QuietaDiasPorDefecto, "mark boxes with no activity for N days or more (0: do not mark). Removes nothing")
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
	case "migrate":
		// Pasa una caja del modelo viejo al de clon propio sin perder estado ni trabajo.
		sub := flag.NewFlagSet("migrate", flag.ContinueOnError)
		sub.SetOutput(stderr)
		wi := sub.String("wi", "", "")
		resuelta := sub.Bool("resolved", false, "a person already fixed a broken migration by hand: clears the mark in the state")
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
	case "times":
		sub := flag.NewFlagSet("times", flag.ContinueOnError)
		sub.SetOutput(stderr)
		if err := sub.Parse(rest[1:]); err != nil {
			return 2
		}
		todos, err := st.Lista()
		if err != nil {
			return escribir(stdout, *jsonOut, "tiempos", false, nil, err)
		}
		return escribir(stdout, *jsonOut, "tiempos", true, reloj.Medir(todos), nil)
	case "resume":
		return verboRetomar(ctx, st, dk, *conDocker, dnsLista, rest[1:], stdout, stderr, *jsonOut)
	case "cool":
		return verboEnfriar(ctx, st, obs, dk, nodoCap, *conDocker, *aplicar, *enfriarMin, perfil.EdicionMaxMB, *contClon, rest[1:], stdout, stderr, *jsonOut)
	case "burn":
		return verboQuemar(ctx, st, quemador, *conDocker, *aplicar, rest[1:], stdout, stderr, *jsonOut)
	default:
		return escribir(stdout, *jsonOut, rest[0], false, nil, &reloj.Error{Codigo: "uso", Mensaje: unknownCommand + rest[0]})
	}
}

// unknownCommand prefixes the usage error of a command that does not exist.
const unknownCommand = "unknown command: "

// operationName is the `operacion` value of a command, for errors raised before dispatch.
func operationName(rest []string) string {
	old := map[string]string{"box": "caja", "publish": "publicar", "prepare": "preparar", "step": "paso",
		"unblock": "destrabar", "comment": "comentar", "verdict": "veredicto", "refine": "refinar",
		"close": "cerrar", "forget": "olvidar", "reconcile": "conciliar", "reopen": "reabrir",
		"status": "estado", "heartbeat": "latido", "list": "lista", "migrate": "migrar",
		"times": "tiempos", "resume": "retomar", "cool": "enfriar", "burn": "quemar"}
	if op, ok := old[rest[0]]; ok {
		return op
	}
	return rest[0]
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
