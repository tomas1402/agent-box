package reloj

import (
	"io"
	"sync"
	"unicode/utf8"
)

// colaCircular guarda solo los últimos max bytes de lo que se le escribe. Los runners la
// usan como stdout y stderr del gate: una suite que imprime cientos de megas no los deja
// en la memoria de boxd, y lo que se lee de un gate rojo es el final.
type colaCircular struct {
	mu      sync.Mutex
	buf     []byte
	max     int
	cortado bool
}

func nuevaCola() *colaCircular { return &colaCircular{max: colaRunner} }

// Cola guarda los últimos bytes de lo que se le escribe.
type Cola interface {
	io.Writer
	String() string
}

// NuevaCola es la cola circular de los runners, para quien lea la salida de otro proceso.
func NuevaCola(max int) Cola { return &colaCircular{max: max} }

func (c *colaCircular) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := len(p)
	if n >= c.max {
		c.buf = append(c.buf[:0], p[n-c.max:]...)
		c.cortado = true
		return n, nil
	}
	if sobra := len(c.buf) + n - c.max; sobra > 0 {
		c.buf = c.buf[:copy(c.buf, c.buf[sobra:])]
		c.cortado = true
	}
	c.buf = append(c.buf, p...)
	return n, nil
}

// String devuelve lo guardado. Si se recortó, no arranca en la mitad de un carácter.
func (c *colaCircular) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.buf
	if c.cortado {
		for len(b) > 0 && !utf8.RuneStart(b[0]) {
			b = b[1:]
		}
	}
	return string(b)
}
