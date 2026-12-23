package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tomas1402/agent-box/boxd/internal/agente"
	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

const usoAgente = "agente alta|evento|turno|tic|estado|lista|frenar|reanudar|aprobar|rechazar|auditoria|baja"

// leerAcotado lee un archivo sin traer a memoria más de max bytes (y uno, para saber que sobra).
func leerAcotado(ruta string, max int64) ([]byte, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return nil, &reloj.Error{Codigo: "uso", Mensaje: "no se pudo leer " + ruta}
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, max+1))
}

func verboAgente(ctx context.Context, g agente.Gestor, aplicar, conDocker bool, args []string, stdout, stderr io.Writer, jsonOut bool) int {
	uso := func(m string) int {
		return escribir(stdout, jsonOut, "agente", false, nil, &reloj.Error{Codigo: "uso", Mensaje: m})
	}
	if len(args) == 0 {
		return uso(usoAgente)
	}
	verbo := args[0]
	op := "agente-" + verbo
	sub := flag.NewFlagSet("agente "+verbo, flag.ContinueOnError)
	sub.SetOutput(stderr)
	id := sub.String("id", "", "")
	mandato := sub.String("mandato", "", "")
	clave := sub.String("clave", "", "")
	archivo := sub.String("archivo", "", "")
	motivo := sub.String("motivo", "", "")
	quien := sub.String("quien", "", "")
	accion := sub.String("accion", "", "")
	hash := sub.String("hash", "", "")
	if err := sub.Parse(args[1:]); err != nil {
		return 2
	}
	if sub.NArg() > 0 {
		return uso("sobra: " + strings.Join(sub.Args(), " "))
	}
	fin := func(datos map[string]any, err error) int {
		return escribir(stdout, jsonOut, op, err == nil, datos, err)
	}
	seco := func(que string) int {
		return fin(map[string]any{"agente": *id, "codigo": "seco", "que": que}, nil)
	}
	switch verbo {
	case "alta":
		b, err := leerAcotado(*mandato, agente.EventoMax)
		if err != nil {
			return fin(nil, err)
		}
		if len(b) > agente.EventoMax {
			return fin(nil, &reloj.Error{Codigo: "mandato_invalido", Mensaje: "el mandato pasa los 64 KB"})
		}
		m, sha, err := g.Alta(*id, b, aplicar)
		if err != nil {
			return fin(nil, err)
		}
		if !aplicar {
			return seco("crearía el agente; vence el " + m.VenceEn)
		}
		return fin(map[string]any{"agente": *id, "mandatoSha": sha, "venceEn": m.VenceEn}, nil)
	case "evento":
		b, err := leerAcotado(*archivo, agente.EventoMax)
		if err != nil {
			return fin(nil, err)
		}
		dup, err := g.Evento(*id, *clave, b)
		return fin(map[string]any{"agente": *id, "descartado": dup}, err)
	case "turno", "tic":
		if !aplicar {
			if verbo == "tic" {
				return seco("correría los turnos que tocan")
			}
			return seco("correría un turno")
		}
		if !conDocker {
			return uso("agente " + verbo + " --aplicar exige --docker")
		}
		if verbo == "tic" {
			pasos, err := g.Tic(ctx)
			return fin(map[string]any{"agentes": pasos}, err)
		}
		r, err := g.Turno(ctx, *id)
		return fin(map[string]any{"agente": *id, "resultado": r}, err)
	case "estado":
		v, err := g.Ver(*id)
		if err != nil {
			return fin(nil, err)
		}
		return fin(map[string]any{"agentes": []agente.Vista{v}}, nil)
	case "lista":
		ids, err := g.IDs()
		if err != nil {
			return fin(nil, err)
		}
		vistas := []agente.Vista{}
		for _, id := range ids {
			v, err := g.Ver(id)
			if err != nil {
				v.ID, v.Causa, v.Motivo = id, "interno", err.Error()
			}
			v.Pendientes, v.Ultimas = nil, nil
			vistas = append(vistas, v)
		}
		return fin(map[string]any{"agentes": vistas}, nil)
	case "frenar":
		return fin(map[string]any{"agente": *id}, g.Frenar(*id, *motivo))
	case "reanudar":
		return fin(map[string]any{"agente": *id}, g.Reanudar(*id, *quien))
	case "aprobar", "rechazar":
		a, err := g.Resolver(*id, *accion, *hash, *quien, verbo == "aprobar")
		if err != nil {
			return fin(nil, err)
		}
		return fin(map[string]any{"agente": *id, "accion": a}, nil)
	case "auditoria":
		entradas, err := g.Auditoria(*id)
		datos := map[string]any{"agente": *id, "lineas": len(entradas)}
		if len(entradas) > 0 {
			datos["ultimoHash"] = entradas[len(entradas)-1].Hash
		}
		if len(entradas) > 20 {
			entradas = entradas[len(entradas)-20:]
		}
		datos["entradas"] = entradas
		return fin(datos, err)
	case "baja":
		if !aplicar {
			if _, err := g.Ver(*id); err != nil {
				return fin(nil, err)
			}
			return seco("daría de baja el agente; la auditoría se conserva")
		}
		return fin(map[string]any{"agente": *id, "baja": true}, g.Baja(*id, conDocker))
	}
	return uso(usoAgente)
}

// humanoAgente es la salida sin --json de los verbos de agente.
func humanoAgente(w io.Writer, op string, ok bool, d map[string]any) {
	texto := func(m map[string]any, k string) string {
		if v := m[k]; v != nil {
			return fmt.Sprint(v)
		}
		return ""
	}
	lista := func(k string) []map[string]any {
		x, _ := d[k].([]any)
		var out []map[string]any
		for _, v := range x {
			if m, si := v.(map[string]any); si {
				out = append(out, m)
			}
		}
		return out
	}
	switch {
	case d["codigo"] == "seco":
		fmt.Fprintf(w, "%s (sin --aplicar): %s\n", op, texto(d, "que"))
	case op == "agente-estado" || op == "agente-lista":
		for _, a := range lista("agentes") {
			atrasado := ""
			if a["atrasado"] == true {
				atrasado = " atrasado"
			}
			fmt.Fprintf(w, "%s: %s%s, %s en cola, %s esperan OK, último turno %s %s\n", texto(a, "id"), texto(a, "estado"), atrasado,
				texto(a, "eventosEnCola"), texto(a, "esperanOk"), o(a["ultimoTurno"], "(nunca)"), texto(a, "motivo"))
			pend, _ := a["pendientes"].([]any)
			for _, x := range pend {
				p, _ := x.(map[string]any)
				fmt.Fprintf(w, "  espera OK: %s %v\n    --accion %s --hash %s\n", texto(p, "tipo"), p["campos"], texto(p, "clave"), texto(p, "hash"))
			}
		}
	case op == "agente-tic":
		for _, a := range lista("agentes") {
			fmt.Fprintf(w, "%s: %s %s\n", texto(a, "id"), o(a["codigo"], "turno ok"), texto(a, "mensaje"))
		}
	case op == "agente-auditoria":
		for _, a := range lista("entradas") {
			fmt.Fprintf(w, "%s %s %s %v\n", texto(a, "seq"), texto(a, "ts"), texto(a, "que"), a["datos"])
		}
		if ok {
			fmt.Fprintf(w, "cadena ok: %s líneas, último hash %s\n", texto(d, "lineas"), texto(d, "ultimoHash"))
		}
	case ok:
		fmt.Fprintf(w, "%s: ok\n", op)
	}
}
