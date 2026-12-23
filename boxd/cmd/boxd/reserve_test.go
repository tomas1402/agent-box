package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// fakeMemory fixes the node memory so the tests do not depend on the machine.
func fakeMemory(t *testing.T, total, available int) {
	t.Helper()
	nodeMemory = func() (int, int, error) { return total, available, nil }
	t.Cleanup(func() { nodeMemory = nil })
}

func readStatus(t *testing.T, path string) reserveStatus {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s reserveStatus
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	return s
}

func running(t *testing.T, state string) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(capDir(state), "corriendo", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func reserve(state, status, mem string, cmd ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	args := append([]string{"--state-dir", state, "reserve", "--id", "job-1", "--mem-mb", mem, "--status-file", status, "--"}, cmd...)
	code := Ejecutar(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestReserveRefusesWithoutRunningCmd(t *testing.T) {
	for _, c := range []struct {
		name, mem, code string
		exit            int
		queued          bool
	}{
		{"no room", "5000", "no_room", exitNoRoom, false},
		{"queued gate goes first", "100", "no_room", exitNoRoom, true},
		{"never fits", "20000", "never_fits", exitNeverFits, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			fakeMemory(t, 16000, 5000)
			dir := t.TempDir()
			if c.queued {
				q := filepath.Join(capDir(dir), "cola")
				os.MkdirAll(q, 0o755)
				os.WriteFile(filepath.Join(q, "1.json"), []byte(fmt.Sprintf(`{"wi":"123","gate":"test","necesitaMb":100,"pid":%d}`, os.Getpid())), 0o644)
			}
			status, mark := filepath.Join(dir, "status.json"), filepath.Join(dir, "ran")
			code, out, errOut := reserve(dir, status, c.mem, "touch", mark)
			if code != c.exit || out != "" {
				t.Fatalf("exit %d, stdout %q, stderr %s", code, out, errOut)
			}
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("CMD ran")
			}
			if s := readStatus(t, status); s.Admitted || s.Code != c.code || s.Reason == "" {
				t.Fatalf("%+v", s)
			}
			if r := running(t, dir); len(r) != 0 {
				t.Fatal(r)
			}
		})
	}
}

func TestReservePassesStdioAndExitCodeAndReleases(t *testing.T) {
	fakeMemory(t, 16000, 9000)
	dir := t.TempDir()
	status := filepath.Join(dir, "status.json")
	// Flags after -- belong to CMD, even the ones boxd knows.
	code, out, errOut := reserve(dir, status, "100", "sh", "-c", `echo "$@"; echo err >&2; cat "`+status+`"; exit 7`, "sh", "--json", "--docker")
	if code != 7 || errOut != "err\n" || out != "--json --docker\n{\"admitted\":true}\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
	if r := running(t, dir); len(r) != 0 {
		t.Fatal("ticket not released: ", r)
	}
	if code, _, _ = reserve(dir, status, "100", "sh", "-c", "kill -TERM $$"); code != 128+int(syscall.SIGTERM) {
		t.Fatal(code)
	}
}

func TestReserveHoldsMemoryButNoGateSlot(t *testing.T) {
	fakeMemory(t, 16000, 9000)
	dir := t.TempDir()
	node := reloj.Nodo{Dir: capDir(dir), Slots: 1, Mem: nodeMemory, NoWait: true}
	release, err := node.Admitir(context.Background(), reloj.ExternalPrefix+"job", "reserve", 3000, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if c := node.Foto(context.Background()); c.GatesCorriendo != 0 || c.ReservadoMB != 3000 {
		t.Fatalf("%+v", c)
	}
	node.NoWait = false
	gate, err := node.Admitir(context.Background(), "123", "test", 1000, nil)
	if err != nil {
		t.Fatal("the reservation took the only gate slot: ", err)
	}
	defer gate()
	// With the gate slot taken, a reservation still gets in.
	node.NoWait = true
	other, err := node.Admitir(context.Background(), reloj.ExternalPrefix+"other", "reserve", 100, nil)
	if err != nil {
		t.Fatal(err)
	}
	other()
}

// The binary is built and signalled for real: stdin and signals cannot be tested in process.
func TestReserveBinaryForwardsStdinAndSignals(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "boxd")
	build := exec.Command("go", "build", "-o", bin, ".")
	if _, err := os.Stat("/System/Library"); err == nil {
		build = exec.Command("go", "build", "-ldflags", "-linkmode=external", "-o", bin, ".")
	}
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(strconv.Itoa(int(sig)), func(t *testing.T) {
			// Sent to boxd only. The child reads a line from stdin, then waits for the signal.
			cmd := exec.Command(bin, "--state-dir", dir, "reserve", "--id", "job-1", "--mem-mb", "1",
				"--status-file", filepath.Join(dir, "status.json"), "--", "sh", "-c",
				`trap 'kill $! 2>/dev/null; echo got; exit 9' INT TERM HUP; read line; sleep 30 >/dev/null 2>&1 & echo "$line"; wait`)
			cmd.Env = append(os.Environ(), "AGENT_BOX_CONF="+os.DevNull)
			cmd.Stdin = strings.NewReader("ready\n")
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer cmd.Process.Kill()
			r := bufio.NewReader(stdout)
			if l, _ := r.ReadString('\n'); l != "ready\n" {
				t.Fatalf("not admitted or no stdin: %q", l)
			}
			cmd.Process.Signal(sig)
			if l, _ := r.ReadString('\n'); l != "got\n" {
				t.Fatalf("signal not forwarded: %q", l)
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 9 {
				t.Fatal(err)
			}
		})
	}
}

// Whatever stops boxd before admission, an old status file must not say that CMD ran.
func TestReserveVoidsAnOldStatusFile(t *testing.T) {
	fakeMemory(t, 8000, 8000)
	conf := filepath.Join(t.TempDir(), "boxd.conf")
	if err := os.WriteFile(conf, []byte("estado-dir=/x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		conf string
		args []string
	}{
		"bad number":        {os.DevNull, []string{"reserve", "--status-file", "S", "--mem-mb", "abc", "--", "true"}},
		"bad global option": {os.DevNull, []string{"--output", "foo", "reserve", "--status-file=S", "--mem-mb", "1", "--id", "a", "--", "true"}},
		"old configuration": {conf, []string{"reserve", "--id", "a", "--mem-mb", "1", "--status-file", "S", "--", "true"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AGENT_BOX_CONF", c.conf)
			status := filepath.Join(t.TempDir(), "status.json")
			if err := os.WriteFile(status, []byte(`{"admitted":true}`), 0o644); err != nil {
				t.Fatal(err)
			}
			for i := range c.args {
				if a := c.args[i]; a == "S" || a == "--status-file=S" {
					c.args[i] = strings.TrimSuffix(a, "S") + status
				}
			}
			var out, errOut bytes.Buffer
			if code := Ejecutar(c.args, &out, &errOut); code == 0 {
				t.Fatal("should have failed")
			}
			if s := readStatus(t, status); s.Admitted || s.Code != "error" {
				t.Fatalf("old status kept: %+v", s)
			}
			if out.Len() > 0 {
				t.Fatalf("stdout belongs to CMD: %s", out.String())
			}
		})
	}
}
