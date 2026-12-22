package reloj

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Todo lo que boxd lee o escribe adentro de un worktree o de un clon pasa por acá. Esos
// árboles los escribe el agente: un enlace simbólico en cualquier tramo del camino haría
// que boxd (que corre como root en el nodo) lea o pise un archivo del host. Cada tramo se
// abre con openat y O_NOFOLLOW desde un descriptor de la raíz, así que no hay ventana entre
// chequear y abrir. Lo que se escribe va a un temporal exclusivo y se renombra.

var errEnlace = errors.New("hay un enlace simbólico en el camino")

type raizConf struct {
	fd   int
	ruta string
}

// abrirRaiz abre el directorio raíz. La raíz es una ruta de confianza (sale del estado de
// boxd): puede pasar por enlaces; lo que cuelga de ella, no.
func abrirRaiz(dir string) (*raizConf, error) {
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: dir, Err: err}
	}
	return &raizConf{fd: fd, ruta: dir}, nil
}

func (r *raizConf) Cerrar() { _ = syscall.Close(r.fd) }

func partes(rel string) ([]string, error) {
	rel = filepath.ToSlash(rel)
	if rel == "" || strings.HasPrefix(rel, "/") || strings.ContainsRune(rel, 0) {
		return nil, errors.New("ruta inválida: " + rel)
	}
	var out []string
	for _, p := range strings.Split(rel, "/") {
		switch p {
		case "", ".":
			continue
		case "..":
			return nil, errors.New("la ruta sale de la raíz: " + rel)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("ruta inválida: " + rel)
	}
	return out, nil
}

func errDeEnlace(err error) error {
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.EMLINK) {
		return errEnlace
	}
	return err
}

// padre abre, tramo por tramo y sin seguir enlaces, el directorio que contiene a rel.
// Devuelve su descriptor (hay que cerrarlo) y el nombre final.
func (r *raizConf) padre(rel string, crear bool) (int, string, error) {
	ps, err := partes(rel)
	if err != nil {
		return -1, "", err
	}
	fd, err := syscall.Dup(r.fd)
	if err != nil {
		return -1, "", err
	}
	syscall.CloseOnExec(fd)
	for _, p := range ps[:len(ps)-1] {
		sig, err := openat(fd, p, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil && crear && errors.Is(err, syscall.ENOENT) {
			if e := mkdirat(fd, p, 0o755); e != nil && !errors.Is(e, syscall.EEXIST) {
				syscall.Close(fd)
				return -1, "", e
			}
			sig, err = openat(fd, p, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		}
		syscall.Close(fd)
		if err != nil {
			return -1, "", &os.PathError{Op: "open", Path: filepath.Join(r.ruta, rel), Err: errDeEnlace(err)}
		}
		fd = sig
	}
	return fd, ps[len(ps)-1], nil
}

// abrir devuelve el archivo (o directorio) de rel, sin seguir ningún enlace.
func (r *raizConf) abrir(rel string, dir bool) (*os.File, error) {
	pfd, nombre, err := r.padre(rel, false)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(pfd)
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if dir {
		flags |= syscall.O_DIRECTORY
	}
	fd, err := openat(pfd, nombre, flags, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: filepath.Join(r.ruta, rel), Err: errDeEnlace(err)}
	}
	return os.NewFile(uintptr(fd), filepath.Join(r.ruta, rel)), nil
}

// Stat describe rel sin seguir enlaces. Un enlace es un error, no un archivo.
func (r *raizConf) Stat(rel string) (os.FileInfo, error) {
	f, err := r.abrir(rel, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// Leer devuelve el contenido de un archivo regular de hasta tope bytes.
func (r *raizConf) Leer(rel string, tope int64) ([]byte, error) {
	f, err := r.abrir(rel, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, &os.PathError{Op: "read", Path: f.Name(), Err: errors.New("no es un archivo común")}
	}
	if st.Size() > tope {
		return nil, &os.PathError{Op: "read", Path: f.Name(), Err: errors.New("archivo demasiado grande")}
	}
	return io.ReadAll(io.LimitReader(f, tope+1))
}

// Listar devuelve las entradas de un directorio.
func (r *raizConf) Listar(rel string) ([]os.DirEntry, error) {
	var f *os.File
	var err error
	if rel == "." || rel == "" {
		fd, e := syscall.Dup(r.fd)
		if e != nil {
			return nil, e
		}
		f = os.NewFile(uintptr(fd), r.ruta)
	} else if f, err = r.abrir(rel, true); err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func nombreTemporal() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ".boxd-" + hex.EncodeToString([]byte(time.Now().Format("150405.000000000")))
	}
	return ".boxd-" + hex.EncodeToString(b[:])
}

// Escribir deja datos en rel: temporal exclusivo en el mismo directorio y rename atómico.
// Si rel era un enlace, el rename lo reemplaza; nunca se escribe a través de él.
func (r *raizConf) Escribir(rel string, datos []byte, modo os.FileMode) error {
	pfd, nombre, err := r.padre(rel, true)
	if err != nil {
		return err
	}
	defer syscall.Close(pfd)
	tmp := nombreTemporal()
	fd, err := openat(pfd, tmp, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, uint32(modo.Perm()))
	if err != nil {
		return &os.PathError{Op: "create", Path: filepath.Join(r.ruta, rel), Err: err}
	}
	f := os.NewFile(uintptr(fd), tmp)
	_, err = f.Write(datos)
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = renameat(pfd, tmp, pfd, nombre)
	}
	if err != nil {
		_ = unlinkat(pfd, tmp, 0)
		return &os.PathError{Op: "write", Path: filepath.Join(r.ruta, rel), Err: err}
	}
	return nil
}

// Crear escribe rel solo si no existe (ni como enlace).
func (r *raizConf) Crear(rel string, datos []byte, modo os.FileMode) error {
	pfd, nombre, err := r.padre(rel, true)
	if err != nil {
		return err
	}
	defer syscall.Close(pfd)
	fd, err := openat(pfd, nombre, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, uint32(modo.Perm()))
	if err != nil {
		return &os.PathError{Op: "create", Path: filepath.Join(r.ruta, rel), Err: err}
	}
	f := os.NewFile(uintptr(fd), nombre)
	_, err = f.Write(datos)
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

// Borrar saca un archivo (o un enlace: se borra el enlace, no su destino).
func (r *raizConf) Borrar(rel string) error {
	pfd, nombre, err := r.padre(rel, false)
	if err != nil {
		return err
	}
	defer syscall.Close(pfd)
	return unlinkat(pfd, nombre, 0)
}

// Renombrar mueve de a hacia a, los dos adentro de la raíz.
func (r *raizConf) Renombrar(de, a string) error {
	p1, n1, err := r.padre(de, false)
	if err != nil {
		return err
	}
	defer syscall.Close(p1)
	p2, n2, err := r.padre(a, true)
	if err != nil {
		return err
	}
	defer syscall.Close(p2)
	return renameat(p1, n1, p2, n2)
}

// BorrarArbol borra rel y todo lo que cuelga, sin salir nunca por un enlace.
func (r *raizConf) BorrarArbol(rel string) error {
	pfd, nombre, err := r.padre(rel, false)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer syscall.Close(pfd)
	return borrarEn(pfd, nombre, 0)
}

func borrarEn(pfd int, nombre string, nivel int) error {
	if nivel > 64 {
		return errors.New("árbol demasiado profundo")
	}
	err := unlinkat(pfd, nombre, 0)
	if err == nil || errors.Is(err, syscall.ENOENT) {
		return nil
	}
	fd, e := openat(pfd, nombre, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return err
	}
	d := os.NewFile(uintptr(fd), nombre)
	ents, e := d.ReadDir(-1)
	if e == nil {
		for _, x := range ents {
			if e = borrarEn(fd, x.Name(), nivel+1); e != nil {
				break
			}
		}
	}
	d.Close()
	if e != nil {
		return e
	}
	return unlinkat(pfd, nombre, atRemoveDir)
}

// Las raíces que boxd conoce: el worktree de cada WI que pasó por el estado. Una ruta que
// cuelga de una de ellas se abre confinada; cualquier otra es un archivo del operador.
var raicesConocidas sync.Map

func registrarRaiz(dir string) {
	if dir != "" && filepath.IsAbs(dir) {
		raicesConocidas.Store(filepath.Clean(dir), true)
	}
}

func raizDe(ruta string) (string, string, bool) {
	ruta = filepath.Clean(ruta)
	mejor := ""
	raicesConocidas.Range(func(k, _ any) bool {
		r := k.(string)
		if strings.HasPrefix(ruta, r+string(os.PathSeparator)) && len(r) > len(mejor) {
			mejor = r
		}
		return true
	})
	if mejor == "" {
		return "", "", false
	}
	return mejor, ruta[len(mejor)+1:], true
}

const topeArtefacto = 64 << 20

// leerArtefacto lee un archivo que dejó la caja (un reporte, una evidencia, el plan).
func leerArtefacto(ruta string) ([]byte, error) {
	raiz, rel, ok := raizDe(ruta)
	if !ok {
		return os.ReadFile(ruta)
	}
	return leerConfinado(raiz, rel, topeArtefacto)
}

// statArtefacto es os.Stat para un archivo de la caja: un enlace no cuenta como archivo.
func statArtefacto(ruta string) (os.FileInfo, error) {
	raiz, rel, ok := raizDe(ruta)
	if !ok {
		return os.Lstat(ruta)
	}
	r, err := abrirRaiz(raiz)
	if err != nil {
		return nil, err
	}
	defer r.Cerrar()
	return r.Stat(rel)
}

func leerConfinado(raiz, rel string, tope int64) ([]byte, error) {
	r, err := abrirRaiz(raiz)
	if err != nil {
		return nil, err
	}
	defer r.Cerrar()
	return r.Leer(rel, tope)
}

func escribirConfinado(raiz, rel string, datos []byte, modo os.FileMode) error {
	r, err := abrirRaiz(raiz)
	if err != nil {
		return err
	}
	defer r.Cerrar()
	return r.Escribir(rel, datos, modo)
}

// CrearDirs deja creado el directorio rel (y los que falten en el camino), sin enlaces.
func (r *raizConf) CrearDirs(rel string) error {
	fd, _, err := r.padre(filepath.Join(rel, "x"), true)
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}
