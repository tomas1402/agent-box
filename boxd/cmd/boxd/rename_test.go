package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The rename is clean: every old Spanish name fails as unknown.
func TestOldSpanishNamesAreRejected(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		c := Ejecutar(args, &out, &errb)
		return c, out.String(), errb.String()
	}
	for _, args := range [][]string{
		{"--json", "--state-dir", dir, "estado", "--wi", "1"},
		{"--json", "--state-dir", dir, "caja", "alta", "--wi", "1"},
	} {
		c, out, _ := run(args...)
		if c == 0 || !strings.Contains(out, `"codigo":"uso"`) || !strings.Contains(out, "unknown command: "+args[3]) {
			t.Fatalf("%v: %d %s", args, c, out)
		}
	}
	if _, out, _ := run("--state-dir", dir, "estado"); !strings.HasPrefix(out, "boxd: uso (unknown command: estado)") {
		t.Fatal(out)
	}
	for _, args := range [][]string{{"--aplicar", "list"}, {"--estado-dir", dir, "list"}} {
		c, _, errb := run(args...)
		if c != 2 || !strings.Contains(errb, "flag provided but not defined") {
			t.Fatalf("%v: %d %s", args, c, errb)
		}
	}
	conf := filepath.Join(dir, "boxd.conf")
	os.WriteFile(conf, []byte("salida=ejecutar\n"), 0o644)
	t.Setenv("AGENT_BOX_CONF", conf)
	if c, _, errb := run("--state-dir", dir, "list"); c != 2 || !strings.Contains(errb, `unknown option "salida=ejecutar"`) {
		t.Fatalf("%d %s", c, errb)
	}
	t.Setenv("AGENT_BOX_CONF", os.DevNull)
	for _, args := range [][]string{
		{"box", "create", "--wi", "1", "--ticket", "ninguno"},
		{"--push-as", "actual", "list"},
		{"--output", "ejecutar", "list"},
	} {
		c, out, _ := run(append([]string{"--json", "--state-dir", dir}, args...)...)
		if c == 0 || !(strings.Contains(out, `"codigo":"ticket_invalido"`) || strings.Contains(out, `"codigo":"uso"`)) {
			t.Fatalf("%v: %d %s", args, c, out)
		}
	}
}

func TestTicketNoneIsStoredAsBefore(t *testing.T) {
	wt, conf, state := harnessAzure(t)
	var out bytes.Buffer
	if c := Ejecutar([]string{"--json", "--apply", "--state-dir", state, "box", "create", "--wi", "12", "--worktree", wt, "--config", conf, "--ticket", "none"}, &out, &bytes.Buffer{}); c != 0 {
		t.Fatalf("%d %s", c, out.String())
	}
	b, _ := os.ReadFile(filepath.Join(state, "12.json"))
	if !strings.Contains(string(b), `"ticket": "ninguno"`) {
		t.Fatalf("%s", b)
	}
}
