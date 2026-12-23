package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// untilTold cancels the context on the first signal that asks boxd to stop, so the gate is stopped
// inside the box and its memory goes back. The second one ends boxd right away. A signal that was
// ignored when boxd started (nohup) stays ignored.
func untilTold(ctx context.Context) (context.Context, func()) {
	var sigs []os.Signal
	for _, s := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT} {
		if !signal.Ignored(s) {
			sigs = append(sigs, s)
		}
	}
	if len(sigs) == 0 {
		return ctx, func() {}
	}
	ctx, stop := signal.NotifyContext(ctx, sigs...)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}
