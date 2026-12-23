package agente

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// textoMax es lo más largo que queda en la auditoría o en un aviso de un texto de afuera.
const textoMax = 4096

// Entrada es una línea de auditoria.jsonl. Hash cubre la línea entera sin el propio hash, y
// Previo es el hash de la anterior.
type Entrada struct {
	Seq    int             `json:"seq"`
	TS     string          `json:"ts"`
	Que    string          `json:"que"`
	Datos  json.RawMessage `json:"datos"`
	Previo string          `json:"previo"`
	Hash   string          `json:"hash"`
}

func sumar(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (e Entrada) calcular() string {
	e.Hash = ""
	b, _ := json.Marshal(e)
	return sumar(b)
}

// limpio deja un texto de afuera listo para guardar: sin credenciales y recortado.
func limpio(s string) string {
	s = reloj.Redactar(s)
	if len(s) > textoMax {
		s = s[:textoMax]
	}
	return strings.ToValidUTF8(s, "")
}

// errRota: la cadena no cierra. No se repara sola.
var errRota = errors.New("auditoría rota")

func rota(f string, a ...any) error { return fmt.Errorf("%w: "+f, append([]any{errRota}, a...)...) }

// leerLinea valida que una línea sea exactamente lo que boxd escribió.
func leerLinea(l []byte) (Entrada, error) {
	var e Entrada
	if err := estricto(l, &e); err != nil {
		return e, rota("línea ilegible")
	}
	b, err := json.Marshal(e)
	if err != nil || !bytes.Equal(b, l) || e.Hash != e.calcular() {
		return e, rota("la línea %d fue cambiada", e.Seq)
	}
	return e, nil
}

// ultima devuelve la última línea, leyendo solo el final del archivo. Sin archivo, cero.
func ultima(ruta string) (Entrada, error) {
	f, err := os.Open(ruta)
	if errors.Is(err, os.ErrNotExist) {
		return Entrada{}, nil
	}
	if err != nil {
		return Entrada{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Entrada{}, err
	}
	for ventana := int64(64 * 1024); ; ventana *= 4 {
		desde := max(st.Size()-ventana, 0)
		b := make([]byte, st.Size()-desde)
		if _, err := f.ReadAt(b, desde); err != nil && err != io.EOF {
			return Entrada{}, err
		}
		if len(b) == 0 {
			return Entrada{}, nil
		}
		if b[len(b)-1] != '\n' {
			return Entrada{}, rota("la última línea está cortada")
		}
		b = b[:len(b)-1]
		i := bytes.LastIndexByte(b, '\n')
		if i >= 0 || desde == 0 {
			return leerLinea(b[i+1:])
		}
	}
}

// Cadena lee y verifica la auditoría entera.
func Cadena(ruta string) ([]Entrada, error) {
	b, err := os.ReadFile(ruta)
	if err != nil {
		return nil, err
	}
	var out []Entrada
	previo := ""
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return out, rota("la última línea está cortada")
		}
		e, err := leerLinea(b[:i])
		if err != nil {
			return out, err
		}
		if e.Seq != len(out)+1 || e.Previo != previo {
			return out, rota("la cadena se corta antes de la línea %d", len(out)+1)
		}
		out, previo, b = append(out, e), e.Hash, b[i+1:]
	}
	return out, nil
}

// anotar agrega una línea detrás de previa y la deja en disco.
func anotar(ruta string, previa Entrada, ahora time.Time, que string, datos map[string]any) (Entrada, error) {
	d, err := json.Marshal(datos)
	if err != nil {
		return previa, err
	}
	e := Entrada{Seq: previa.Seq + 1, TS: ahora.UTC().Format(time.RFC3339), Que: que, Datos: d, Previo: previa.Hash}
	e.Hash = e.calcular()
	b, err := json.Marshal(e)
	if err != nil {
		return previa, err
	}
	f, err := os.OpenFile(ruta, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return previa, err
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		return previa, err
	}
	if err := f.Sync(); err != nil {
		return previa, err
	}
	return e, nil
}
