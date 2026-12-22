package reloj

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestSinDependenciasPidePrepararYNoCuentaFallo(t *testing.T) {
	st, wt := preparar(t, cfgBueno)
	marca := filepath.Join(wt, ".caja", "adelgazado")
	_ = os.MkdirAll(filepath.Dir(marca), 0o755)
	if err := os.WriteFile(marca, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c := &cuenta{exit: 1}
	w, _ := st.Load("123")
	inf, err := Paso(context.Background(), st, "123", w.Gates[0].Nombre, c, nil, ahoraFijo())
	if err != nil || inf.Codigo != "sin_dependencias" || c.n != 0 {
		t.Fatalf("%+v %v corridas %d", inf, err, c.n)
	}
	if inf := publicarCon(t, st, &Registro{}, nil); inf.Codigo != "sin_dependencias" {
		t.Fatalf("%+v", inf)
	}
	if w, _ := st.Load("123"); w.FallosSeguidos != 0 {
		t.Fatal("no es un fallo del cambio")
	}
	prep := func(exit int) {
		w, _ := st.Load("123")
		w.Setup = []string{"instalar"}
		_ = st.Save(w)
		if _, err := Preparar(context.Background(), st, "123", Opciones{Runner: &cuenta{exit: exit}, Perfil: PerfilPorDefecto()}); err != nil {
			t.Fatal(err)
		}
	}
	prep(1)
	if _, err := os.Stat(marca); err != nil {
		t.Fatal("un setup en rojo no la saca")
	}
	prep(0)
	if inf := publicarCon(t, st, &Registro{}, nil); !inf.Publico {
		t.Fatalf("%+v", inf)
	}
}
