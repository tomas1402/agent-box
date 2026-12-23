package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// capacidades dice qué entiende este binario, para que el plugin de avisos y los
// scripts de deploy sepan si ya corre la versión con los campos nuevos del latido.
var capacidades = []string{"preflight", "fallo", "capacidad", "cola", "enfriar", "quemar", "harness", "quieta", "reserve"}

// rutaMeminfo y rutaBoxEnv se cambian en los tests.
var (
	rutaMeminfo = "/proc/meminfo"
	rutaBoxEnv  = "/etc/agent-box/box.env"
)

// presupuestoAuto es la RAM física menos el margen. Sin /proc/meminfo (la Mac), 12 GiB.
func presupuestoAuto(margenMB int) int {
	total, _, err := reloj.LeerMeminfo(rutaMeminfo)
	if err != nil || total-margenMB <= 0 {
		return 12288
	}
	return total - margenMB
}

func capDir(estado string) string       { return filepath.Join(estado, "capacidad") }
func aprendidoDir(estado string) string { return filepath.Join(estado, "aprendido") }

func partirDNS(s string) []string {
	var out []string
	for _, ip := range strings.Split(s, ",") {
		if ip = strings.TrimSpace(ip); ip != "" {
			out = append(out, ip)
		}
	}
	return out
}

// raizWorktrees: la opción, o WORKSPACE/wt de box.env. Vacía: quemar no borra nada.
func raizWorktrees(opcion string) string {
	if strings.TrimSpace(opcion) != "" {
		return opcion
	}
	return reloj.RaizDeBoxEnv(rutaBoxEnv)
}

func codigoDe(err error) string {
	if e, ok := err.(*reloj.Error); ok {
		return e.Codigo
	}
	return "interno"
}

// conCola pone en cada caja su lugar en la cola del nodo, leído de los tickets vivos:
// un boxd que murió esperando no deja una cola fantasma en el latido.
func conCola(n *reloj.Nodo, cajas []reloj.WI) []reloj.WI {
	for i := range cajas {
		cajas[i].Cola = n.PosicionEnCola(cajas[i].ID)
	}
	return cajas
}

// QuietaDiasPorDefecto: desde cuántos días sin actividad `lista` marca una caja como quieta.
const QuietaDiasPorDefecto = 7

// conQuietas marca las cajas sin actividad real hace dias días o más. Solo informa.
func conQuietas(cajas []reloj.WI, dias int, ahora time.Time) []reloj.WI {
	if dias <= 0 {
		return cajas
	}
	for i := range cajas {
		if d := reloj.DiasQuieta(cajas[i], ahora); d >= dias {
			cajas[i].QuietaDias = d
		}
	}
	return cajas
}

// verboHarness lleva a una caja viva un cambio de cmd o memMb del harness. Sin --aplicar
// muestra la diferencia.
func verboHarness(st reloj.Store, aplicar bool, args []string, stdout, stderr io.Writer, jsonOut bool) int {
	sub := flag.NewFlagSet("harness", flag.ContinueOnError)
	sub.SetOutput(stderr)
	wi := sub.String("wi", "", "")
	cfg := sub.String("config", "", "el harness nuevo, fuera del worktree")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if *wi == "" || *cfg == "" {
		return escribir(stdout, jsonOut, "harness", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "harness --wi ID --config harness.json"})
	}
	r, err := reloj.AplicarHarness(st, *wi, *cfg, aplicar, time.Now())
	if err != nil {
		return escribir(stdout, jsonOut, "harness", false, nil, err)
	}
	return escribir(stdout, jsonOut, "harness", true, r, nil)
}

func verboRetomar(ctx context.Context, st reloj.Store, dk reloj.Docker, conDocker bool, dns []string, args []string, stdout, stderr io.Writer, jsonOut bool) int {
	sub := flag.NewFlagSet("retomar", flag.ContinueOnError)
	sub.SetOutput(stderr)
	wi := sub.String("wi", "", "")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if !conDocker {
		return escribir(stdout, jsonOut, "retomar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "retomar exige --docker"})
	}
	if _, err := st.Load(*wi); err != nil {
		return escribir(stdout, jsonOut, "retomar", false, nil, err)
	}
	arrancada, err := reloj.Calentar(ctx, st, dk, *wi, dns, time.Now())
	if err != nil {
		return escribir(stdout, jsonOut, "retomar", false, nil, err)
	}
	return escribir(stdout, jsonOut, "retomar", true, map[string]any{"wi": *wi, "arrancada": arrancada}, nil)
}

func verboEnfriar(ctx context.Context, st reloj.Store, obs reloj.GitCLI, dk reloj.Calefactor, n *reloj.Nodo, conDocker, aplicar bool, minutos int, contenedor string, args []string, stdout, stderr io.Writer, jsonOut bool) int {
	sub := flag.NewFlagSet("enfriar", flag.ContinueOnError)
	sub.SetOutput(stderr)
	wi := sub.String("wi", "", "solo esta caja")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if !conDocker {
		return escribir(stdout, jsonOut, "enfriar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "enfriar exige --docker"})
	}
	if minutos <= 0 {
		return escribir(stdout, jsonOut, "enfriar", true, map[string]any{"apagado": true, "cajas": []reloj.ResultadoEnfriar{}}, nil)
	}
	e := reloj.Enfriador{Git: obs, Docker: dk, Nodo: n, Umbral: time.Duration(minutos) * time.Minute, ContenedorAgentes: contenedor}
	rs, err := e.Barrer(ctx, st, aplicar, *wi)
	if err != nil {
		return escribir(stdout, jsonOut, "enfriar", false, nil, err)
	}
	return escribir(stdout, jsonOut, "enfriar", true, map[string]any{"cajas": rs, "aplicado": aplicar, "umbralMin": minutos}, nil)
}

func verboQuemar(ctx context.Context, st reloj.Store, q reloj.Quemador, conDocker, aplicar bool, args []string, stdout, stderr io.Writer, jsonOut bool) int {
	sub := flag.NewFlagSet("quemar", flag.ContinueOnError)
	sub.SetOutput(stderr)
	wi := sub.String("wi", "", "la caja a quemar (cerrada)")
	cerradas := sub.Bool("cerradas", false, "todas las cajas cerradas que todavía no se quemaron")
	if err := sub.Parse(args); err != nil {
		return 2
	}
	if (*wi == "") == !*cerradas {
		return escribir(stdout, jsonOut, "quemar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "quemar --wi ID | quemar --cerradas"})
	}
	if aplicar && !conDocker {
		return escribir(stdout, jsonOut, "quemar", false, nil, &reloj.Error{Codigo: "uso", Mensaje: "quemar --aplicar exige --docker (borra el contenedor)"})
	}
	if *wi != "" {
		p, err := q.Quemar(ctx, st, *wi, aplicar, false)
		if err != nil {
			return escribir(stdout, jsonOut, "quemar", false, p, err)
		}
		return escribir(stdout, jsonOut, "quemar", true, p, nil)
	}
	todos, _ := st.Lista()
	filas := []map[string]any{}
	for _, w := range todos {
		if w.Fase != reloj.Cerrado || w.Quemada {
			continue
		}
		p, err := q.Quemar(ctx, st, w.ID, aplicar, false)
		fila := map[string]any{"plan": p}
		if err != nil {
			fila["error"] = map[string]string{"codigo": codigoDe(err), "mensaje": err.Error()}
		}
		filas = append(filas, fila)
	}
	return escribir(stdout, jsonOut, "quemar", true, map[string]any{"cajas": filas, "aplicado": aplicar}, nil)
}
