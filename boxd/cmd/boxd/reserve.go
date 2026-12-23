package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/tomas1402/agent-box/boxd/internal/reloj"
)

// Exit codes of reserve when CMD did not run. The status file is the authority: CMD may
// use these numbers too.
const (
	exitUsage     = 2
	exitNeverFits = 69 // EX_UNAVAILABLE
	exitError     = 70 // EX_SOFTWARE
	exitNoRoom    = 75 // EX_TEMPFAIL
)

// nodeMemory returns total and available MB. Nil means /proc/meminfo; tests replace it.
var nodeMemory func() (int, int, error)

type reserveStatus struct {
	Admitted bool   `json:"admitted"`
	Code     string `json:"code,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

func writeStatus(path string, s reserveStatus) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// runReserve runs CMD on the host while its memory counts against the node's admission
// budget. boxd writes nothing to stdout: the three streams belong to CMD.
func runReserve(ctx context.Context, node reloj.Nodo, args []string, stdout, stderr io.Writer) int {
	sub := flag.NewFlagSet("reserve", flag.ContinueOnError)
	sub.SetOutput(stderr)
	id := sub.String("id", "", "id of the reservation (same rules as a work item id)")
	memMB := sub.Int("mem-mb", 0, "MB of the node's admission budget to hold")
	statusFile := sub.String("status-file", "", "where to write whether CMD was admitted")
	if err := sub.Parse(args); err != nil {
		return exitUsage
	}
	cmdArgs := sub.Args()
	separated := len(args) > len(cmdArgs) && args[len(args)-len(cmdArgs)-1] == "--"
	if *statusFile == "" {
		fmt.Fprintln(stderr, "boxd: reserve needs --status-file")
		return exitUsage
	}
	refuse := func(exit int, code, reason string) int {
		if err := writeStatus(*statusFile, reserveStatus{Code: code, Reason: reason}); err != nil {
			fmt.Fprintln(stderr, "boxd: cannot write the status file:", err)
		}
		fmt.Fprintf(stderr, "boxd: reserve: %s: %s\n", code, reason)
		return exit
	}
	if err := reloj.ValidarID(*id); err != nil {
		return refuse(exitUsage, "error", "invalid --id: "+err.Error())
	}
	if *memMB <= 0 {
		return refuse(exitUsage, "error", "--mem-mb must be greater than 0")
	}
	if !separated || len(cmdArgs) == 0 {
		return refuse(exitUsage, "error", "missing -- CMD")
	}
	path, err := exec.LookPath(cmdArgs[0])
	if err != nil {
		return refuse(exitError, "error", err.Error())
	}

	// Registered before admitting, so a signal that arrives early still reaches CMD.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)

	node.NoWait = true
	release, err := node.Admitir(ctx, reloj.ExternalPrefix+*id, "reserve", *memMB, nil)
	if err != nil {
		var e *reloj.Error
		if errors.As(err, &e) {
			switch e.Codigo {
			case "sin_lugar":
				return refuse(exitNoRoom, "no_room", e.Mensaje)
			case "no_entra":
				return refuse(exitNeverFits, "never_fits", e.Mensaje)
			}
		}
		return refuse(exitError, "error", err.Error())
	}
	defer release()

	cmd := exec.Command(path, cmdArgs[1:]...)
	cmd.Args[0] = cmdArgs[0]
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
	if err := writeStatus(*statusFile, reserveStatus{Admitted: true}); err != nil {
		fmt.Fprintln(stderr, "boxd: cannot write the status file, CMD not run:", err)
		return exitError
	}
	if err := cmd.Start(); err != nil {
		return refuse(exitError, "error", err.Error())
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for {
		select {
		case s := <-signals:
			_ = cmd.Process.Signal(s)
		case err := <-done:
			if cmd.ProcessState == nil {
				fmt.Fprintln(stderr, "boxd: reserve:", err)
				return exitError
			}
			if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				return 128 + int(ws.Signal())
			}
			return cmd.ProcessState.ExitCode()
		}
	}
}
