package reloj

import "testing"

func TestPreflightPushSinPermisoEsAvisoNoFrena(t *testing.T) {
	r := Preflight{}.cerrar(ResultadoPreflight{OK: true}, []ChequeoPreflight{
		{Nombre: "clon", OK: true},
		{Nombre: "push", Codigo: PreflightError, Detalle: "cannot change to wt: Permission denied"},
		{Nombre: "tracker", OK: true},
	})
	if !r.OK || !r.Chequeos[1].Aviso {
		t.Fatalf("push sin permiso tiene que ser aviso y no frenar: %+v", r)
	}
}

func TestPreflightPushCredencialVencidaFrena(t *testing.T) {
	r := Preflight{}.cerrar(ResultadoPreflight{OK: true}, []ChequeoPreflight{
		{Nombre: "clon", OK: true},
		{Nombre: "push", Codigo: CredencialVencida},
	})
	if r.OK || r.Codigo != CredencialVencida {
		t.Fatalf("push con credencial vencida tiene que frenar: %+v", r)
	}
}
