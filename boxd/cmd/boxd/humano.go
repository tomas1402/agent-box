package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// shownOps is the English name printed for each `operacion` value.
var shownOps = map[string]string{"caja": "box", "caja-alta": "box create", "caja-baja": "box remove",
	"publicar": "publish", "preparar": "prepare", "paso": "step", "destrabar": "unblock",
	"comentar": "comment", "veredicto": "verdict", "refinar": "refine", "plan-validar": "plan validate",
	"plan-veredicto": "plan verdict", "cerrar": "close", "olvidar": "forget", "conciliar": "reconcile",
	"reabrir": "reopen", "estado": "status", "latido": "heartbeat", "lista": "list", "migrar": "migrate",
	"tiempos": "times", "retomar": "resume", "enfriar": "cool", "quemar": "burn"}

func shown(op string) string {
	if s, ok := shownOps[op]; ok {
		return s
	}
	return op
}

// humano imprime el resultado para una persona. Con --json sale el objeto entero;
// sin --json, esto: lo mismo, en pocas líneas y sin tener que saber la forma del JSON.
func humano(w io.Writer, op string, ok bool, datos any, codigo, mensaje string) {
	var d map[string]any
	if b, err := json.Marshal(datos); err == nil {
		_ = json.Unmarshal(b, &d)
	}
	if inf, si := d["informe"].(map[string]any); si {
		d = inf
	}
	if pre, si := d["preflight"].(map[string]any); si && op != "latido" {
		d = pre
	}
	switch {
	case d["chequeos"] != nil:
		chequeos(w, d["chequeos"].([]any))
		if ok {
			fmt.Fprintf(w, "%s: ok\n", shown(op))
		}
	case d["wi"] != nil && d["memoria"] != nil: // un informe: publicar, paso, preparar
		informe(w, op, d)
	case op == "tiempos":
		tiempos(w, d)
	case d["cajas"] != nil:
		tabla(w, d["cajas"].([]any))
	case d["cambios"] != nil && d["hash"] != nil:
		harness(w, d)
	case d["fase"] != nil && d["id"] != nil:
		if v, si := d["veredicto"].(map[string]any); si && op == "veredicto" {
			que := "rejected"
			if v["aprobado"] == true {
				que = "approved"
			}
			sha, _ := v["sha"].(string)
			if len(sha) > 8 {
				sha = sha[:8]
			}
			fmt.Fprintf(w, "verdict recorded: commit %s %s by %v. A new commit needs a new review.\n", sha, que, v["quien"])
		}
		unaCaja(w, d)
	case d["spec"] != nil:
		spec, _ := d["spec"].(map[string]any)
		if d["codigo"] == "seco" {
			fmt.Fprintf(w, "%s (without --apply): would create box %v with a ceiling of %v MB\n", shown(op), spec["Nombre"], spec["MemoryMaxMB"])
		} else if d["creada"] == true {
			fmt.Fprintf(w, "work item %v admitted; box %v created (ceiling %v MB, runtime %s)\n", d["wi"], spec["Nombre"], spec["MemoryMaxMB"], o(spec["Runtime"], "docker's default"))
		} else {
			fmt.Fprintf(w, "work item %v admitted, without a box (--docker is missing)\n", d["wi"])
		}
	case d["convertir"] != nil: // migrar
		if d["codigo"] == "seco" {
			que := "it is already a clone: would only recreate the box and check its mounts"
			if d["convertir"] == true {
				que = fmt.Sprintf("would turn the git worktree (clone %v) into its own clone, in place, and recreate the box", d["clon"])
			}
			fmt.Fprintf(w, "migrate %v (without --docker --apply): %s. Remote: %s\n", d["wi"], que, o(d["remoto"], "(the harness does not have the repo URL)"))
		} else if ok {
			fmt.Fprintf(w, "work item %v migrated to its own clone; box recreated without the clone's .git\n", d["wi"])
		}
		if d["deshecho"] == true {
			fmt.Fprintf(w, "migrate %v failed and was rolled back: the worktree and the box are as they were\n", d["wi"])
		}
		if avisos, si := d["avisos"].([]any); si {
			for _, a := range avisos {
				fmt.Fprintf(w, "  %v\n", a)
			}
		}
	case d["version"] != nil:
		fmt.Fprintf(w, "boxd %v\n", d["version"])
	case ok:
		fmt.Fprintf(w, "%s: ok\n", shown(op))
	}
	if !ok && codigo != "" && d["memoria"] == nil {
		name := shown(op)
		if strings.HasPrefix(mensaje, unknownCommand) {
			name = "boxd" // an old command name must not be shown translated
		}
		fmt.Fprintf(w, "%s: %s", name, codigo)
		if mensaje != "" {
			fmt.Fprintf(w, " (%s)", mensaje)
		}
		fmt.Fprintln(w)
	}
}

func tiempos(w io.Writer, d map[string]any) {
	fmt.Fprintf(w, "box %v h · wall clock %v h · parallel %v h · span %v h · %v boxes · %v finished (median %v h) · %v trimmed\n",
		d["cajaH"], d["relojH"], d["paraleloH"], d["spanH"], d["n"], d["nTerminados"], d["medianaTerminadosH"], d["recortados"])
	repos, _ := d["porRepo"].([]any)
	for _, x := range repos {
		r, _ := x.(map[string]any)
		fmt.Fprintf(w, "  %-20s n=%v  box %v h  median %v h  finished %v (median %v h)  wall clock %v h\n",
			r["repo"], r["n"], r["activoH"], r["medianaH"], r["nTerminados"], r["medianaTerminadosH"], r["relojH"])
	}
}

func o(v any, si string) string {
	if s, _ := v.(string); s != "" {
		return s
	}
	return si
}

func informe(w io.Writer, op string, d map[string]any) {
	gates, _ := d["gates"].([]any)
	for _, x := range gates {
		g, _ := x.(map[string]any)
		exit, _ := g["exit"].(float64)
		ms, _ := g["ms"].(float64)
		marca := "ok  "
		switch {
		case exit == -1 && ms == 0:
			marca = "..  " // en seco: todavía no corrió
		case g["preexisting"] == true:
			marca = "base" // falla igual que en la base
		case exit != 0:
			marca = "FAIL"
		}
		fmt.Fprintf(w, "  %s  %-22v exit %-4.0f %5.0f s\n", marca, g["nombre"], exit, ms/1000)
	}
	// De un gate rojo, el final de su salida: es lo que hay que leer para arreglarlo.
	for _, x := range gates {
		g, _ := x.(map[string]any)
		exit, _ := g["exit"].(float64)
		cola, _ := g["cola"].(string)
		if exit <= 0 || g["preexisting"] == true || strings.TrimSpace(cola) == "" {
			continue
		}
		lineas := strings.Split(strings.TrimRight(cola, "\n"), "\n")
		if len(lineas) > 15 {
			lineas = lineas[len(lineas)-15:]
		}
		fmt.Fprintf(w, "\n  --- %v, last lines ---\n", g["nombre"])
		for _, l := range lineas {
			fmt.Fprintf(w, "  | %s\n", l)
		}
	}
	codigo, _ := d["codigo"].(string)
	switch {
	case d["publico"] == true:
		if pr, _ := d["pr"].(string); pr != "" {
			fmt.Fprintf(w, "\npublished: %s\n", pr)
		} else {
			fmt.Fprintln(w, "\npublished: the gates exited zero and the work item is listo. The harness has no tracker, so no PR was opened and nothing was commented.")
		}
	case codigo == "ensayo_verde":
		fmt.Fprintln(w, "\nensayo_verde: the gates exited zero. Nothing was written to the tracker. If the informe rule is on, the HTML is in .caja/informe.html. --output execute publishes for real.")
	case codigo == "seco":
		fmt.Fprintln(w, "\nwithout --apply: these are the gates that would run.")
	case codigo != "":
		fmt.Fprintf(w, "\n%s: %s (phase: %v)\n", shown(op), codigo, d["fase"])
		if det, _ := d["detalle"].(string); det != "" {
			fmt.Fprintf(w, "  %s\n", det)
		}
	case op == "paso" || op == "preparar":
		fmt.Fprintf(w, "\n%s: ok\n", shown(op))
	}
}

func unaCaja(w io.Writer, c map[string]any) {
	fmt.Fprintf(w, "work item %v · %v", c["id"], c["fase"])
	if a, si := c["actividad"].(map[string]any); si {
		fmt.Fprintf(w, " · %v %v", a["etapa"], o(a["detalle"], ""))
	}
	fmt.Fprintln(w)
	if t := o(c["titulo"], ""); t != "" {
		fmt.Fprintln(w, " ", t)
	}
	fmt.Fprintf(w, "  worktree: %v\n", c["worktree"])
	if c["modelo"] == "viejo" && c["quemada"] != true {
		fmt.Fprintf(w, "  old model: the box has the clone's .git mounted. `boxd --docker --apply migrate --wi %v` moves it to its own clone\n", c["id"])
	}
	if g := o(c["ultimoGate"], ""); g != "" {
		fmt.Fprintf(w, "  stopped at %s, %v of 3 failures in a row\n", g, c["fallosSeguidos"])
	}
	if co, si := c["corrida"].(map[string]any); si {
		fmt.Fprintf(w, "  last run (%v):", co["tipo"])
		gs, _ := co["gates"].([]any)
		for _, x := range gs {
			g, _ := x.(map[string]any)
			marca := "ok"
			if g["verde"] != true {
				marca = "FAIL"
			}
			fmt.Fprintf(w, " %v=%s", g["nombre"], marca)
		}
		fmt.Fprintln(w)
	}
}

func tabla(w io.Writer, cajas []any) {
	if len(cajas) == 0 {
		fmt.Fprintln(w, "there are no boxes. Create one with: boxd --docker --apply box create --wi ID --worktree DIR --config harness.json")
		return
	}
	fmt.Fprintf(w, "%-10s %-11s %-12s %-12s %s\n", "WI", "PHASE", "STAGE", "RAM", "NOW")
	viejas := 0
	for _, x := range cajas {
		c, _ := x.(map[string]any)
		etapa, detalle, ram := "-", "", "no box"
		if a, si := c["actividad"].(map[string]any); si {
			etapa, detalle = o(a["etapa"], "-"), o(a["detalle"], "")
		}
		if m, si := c["metricas"].(map[string]any); si {
			ram = fmt.Sprintf("%.0f/%.0f MB", m["memMb"], m["techoMb"])
		} else if _, hay := c["metricas"]; !hay {
			ram = "-"
		}
		if c["modelo"] == "viejo" && c["quemada"] != true {
			viejas++
			detalle = strings.TrimSpace("[old model] " + detalle)
		}
		if q, _ := c["quietaDias"].(float64); q > 0 {
			detalle = strings.TrimSpace(fmt.Sprintf("%s · idle for %.0f days", detalle, q))
		}
		fmt.Fprintf(w, "%-10v %-11v %-12s %-12s %s\n", c["id"], c["fase"], etapa, ram, detalle)
	}
	if viejas > 0 {
		fmt.Fprintf(w, "%d on the old model (the box has the clone's .git mounted): `boxd --docker --apply migrate --wi ID` moves them to their own clone\n", viejas)
	}
}

func harness(w io.Writer, d map[string]any) {
	cambios, _ := d["cambios"].([]any)
	for _, x := range cambios {
		c, _ := x.(map[string]any)
		fmt.Fprintf(w, "  %v.%v: %v -> %v\n", c["gate"], c["campo"], c["antes"], c["despues"])
	}
	nt, _ := d["noTocado"].([]any)
	for _, x := range nt {
		fmt.Fprintf(w, "  not touched: %v\n", x)
	}
	switch {
	case len(cambios) == 0:
		fmt.Fprintf(w, "harness %v: box %v already has that cmd and memMb\n", d["hash"], d["wi"])
	case d["aplicado"] == true:
		fmt.Fprintf(w, "harness %v applied to box %v: it counts from the next gate\n", d["hash"], d["wi"])
	default:
		fmt.Fprintf(w, "without --apply: this is what would change in box %v (harness %v)\n", d["wi"], d["hash"])
	}
}

func chequeos(w io.Writer, cs []any) {
	for _, x := range cs {
		c, _ := x.(map[string]any)
		marca := "ok  "
		if c["ok"] != true {
			marca = "BAD "
		}
		fmt.Fprintf(w, "%s %-8v %v", marca, c["nombre"], c["como"])
		if c["ok"] != true {
			fmt.Fprintf(w, ": %v", c["codigo"])
		}
		fmt.Fprintln(w)
	}
}
