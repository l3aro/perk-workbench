package tea

import (
	"context"
	"errors"
	"io"
	"testing"
)

func TestTerminalSessionPanicDuringQuitIsReported(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	started := make(chan struct{})
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_ = p.WithTerminal(func(ctx context.Context, _ io.Reader, _ io.Writer) error {
			close(started)
			<-ctx.Done()
			panic("owner failed during shutdown")
		})
	}()
	terminalAwait(t, started)
	p.Quit()
	if got := terminalAwait(t, panicked); got != "owner failed during shutdown" {
		t.Fatalf("panic = %v", got)
	}
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramPanic) {
		t.Fatalf("program error = %v", err)
	}
}

func TestTerminalSessionCallbackPanicShutsDownBeforeRepanic(t *testing.T) {
	p, w, done, _ := terminalTestProgram(t)
	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		_ = p.WithTerminal(func(context.Context, io.Reader, io.Writer) error {
			w.setOwned(true)
			defer w.setOwned(false)
			panic("owner failed")
		})
	}()
	if got := terminalAwait(t, panicked); got != "owner failed" {
		t.Fatalf("panic = %v", got)
	}
	terminalAwait(t, done)
	if _, violation := w.snapshot(); violation {
		t.Fatal("program wrote before panicking owner returned")
	}
}
