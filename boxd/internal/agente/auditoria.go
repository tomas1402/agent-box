package agente

import (
	"bufio"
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
	"unicode"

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

// esControl: caracteres de control (C0, C1) y de formato, incluidos los que cambian el
// sentido del texto en pantalla. Tab y salto de línea se permiten.
func esControl(r rune) bool {
	return r != '\t' && r != '\n' && (unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp))
}

func conControl(s string) bool { return strings.ContainsFunc(s, esControl) }

// limpio deja un texto de afuera listo para guardar: sin credenciales, sin caracteres de
// control y recortado.
func limpio(s string) string {
	s = strings.Map(func(r rune) rune {
		if esControl(r) {
			return '\uFFFD'
		}
		return r
	}, reloj.Redactar(s))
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

// lineaMax corta la lectura de una línea que boxd no pudo haber escrito.
const lineaMax = 4 << 20

// Verificar recorre la cadena línea por línea, sin cargar el archivo, y devuelve cuántas
// hay y las últimas n. audSeq y audHash son lo que el estado dice que tiene que estar.
func Verificar(ruta string, n, audSeq int, audHash string) (total int, ultimas []Entrada, err error) {
	f, err := os.Open(ruta)
	if errors.Is(err, os.ErrNotExist) && audSeq > 0 {
		return 0, nil, rota("falta el archivo")
	}
	if err != nil {
		return 0, nil, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	previo := ""
	for {
		var l []byte
		for {
			parte, e := r.ReadSlice('\n')
			l = append(l, parte...)
			if len(l) > lineaMax {
				return total, ultimas, rota("la línea %d es demasiado larga", total+1)
			}
			if e == bufio.ErrBufferFull {
				continue
			}
			err = e
			break
		}
		if err == io.EOF && len(l) == 0 {
			break
		}
		if err == io.EOF {
			return total, ultimas, rota("la última línea está cortada")
		}
		if err != nil {
			return total, ultimas, err
		}
		e, err := leerLinea(l[:len(l)-1])
		if err != nil {
			return total, ultimas, err
		}
		if e.Seq != total+1 || e.Previo != previo {
			return total, ultimas, rota("la cadena se corta antes de la línea %d", total+1)
		}
		total, previo = e.Seq, e.Hash
		if e.Seq == audSeq && e.Hash != audHash {
			return total, ultimas, rota("la línea %d no es la que respalda el estado", e.Seq)
		}
		if ultimas = append(ultimas, e); len(ultimas) > n {
			ultimas = ultimas[1:]
		}
	}
	if total < audSeq {
		return total, ultimas, rota("le faltan líneas al final")
	}
	return total, ultimas, nil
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
