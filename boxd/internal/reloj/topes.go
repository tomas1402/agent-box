package reloj

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

// PidsPorDefecto es el techo de procesos e hilos de una caja. Alcanza para una suite con
// navegador y frena un bucle de forks.
const PidsPorDefecto = 4096

// CPUsPorDefecto deja dos núcleos afuera de cada caja (al menos uno adentro).
func CPUsPorDefecto(nucleos int) string {
	if nucleos-2 < 1 {
		return "1"
	}
	return strconv.Itoa(nucleos - 2)
}

// topes son los techos de CPU y de procesos de este nodo. Los núcleos los dice docker: en una
// Mac corre en una máquina virtual con menos que el host, y rechaza un --cpus mayor.
func (d Docker) topes(ctx context.Context) (string, int) {
	cpus, pids := d.CPUs, d.Pids
	if cpus == "" {
		n := runtime.NumCPU()
		if out, err := d.salida(ctx, "info", "-f", "{{.NCPU}}"); err == nil {
			if v, err := strconv.Atoi(strings.TrimSpace(out)); err == nil && v > 0 {
				n = v
			}
		}
		cpus = CPUsPorDefecto(n)
	}
	if pids <= 0 {
		pids = PidsPorDefecto
	}
	return cpus, pids
}

// asegurarTopes le pone los techos que falten a una caja creada antes de que existieran. No
// pisa los que ya tiene. Si docker no puede, avisa y el gate corre igual, como antes.
func (d Docker) asegurarTopes(ctx context.Context, id string) {
	out, err := d.salida(ctx, "inspect", "-f", "{{.HostConfig.NanoCpus}} {{.HostConfig.PidsLimit}}", "box-"+id)
	nano, limPids, ok := strings.Cut(strings.TrimSpace(out), " ")
	if err != nil || !ok {
		return
	}
	cpus, pids := d.topes(ctx)
	args := []string{"update"}
	if nano == "0" {
		args = append(args, "--cpus", cpus)
	}
	// Sin techo, docker muestra <nil>, <no value>, 0 o -1 según la versión.
	if n, err := strconv.Atoi(limPids); err != nil || n <= 0 {
		args = append(args, "--pids-limit", strconv.Itoa(pids))
	}
	if len(args) == 1 {
		return
	}
	if _, err := d.salida(ctx, append(args, "box-"+id)...); err != nil && d.Avisar != nil {
		d.Avisar(fmt.Sprintf("box-%s sigue sin techo de CPU o de procesos: %v", id, err))
	}
}
