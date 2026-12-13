package tea

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
)

type barrierExec struct {
	run func() error
}
func (c *barrierExec) Run() error { return c.run() }
func (*barrierExec) SetStdin(io.Reader) {}
func (*barrierExec) SetStdout(io.Writer) {}
func (*barrierExec) SetStderr(io.Writer) {}

func TestTerminalSessionDiscardsDeferredExecOnShutdown(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- p.WithTerminal(func(ctx context.Context, _ io.Reader, _ io.Writer) error {
			close(started)
			<-ctx.Done()
			close(canceled)
			<-release
			return ctx.Err()
		})
	}()
	terminalAwait(t, started)
	executed := make(chan struct{}, 1)
	p.Send(execMsg{cmd: &barrierExec{run: func() error { executed <- struct{}{}; return nil }}})
	ping := make(terminalPing)
	p.Send(ping)
	terminalAwait(t, ping)
	go p.Kill()
	terminalAwait(t, canceled)
	close(release)
	terminalAwait(t, result)
	terminalAwait(t, done)
	select { case <-executed: t.Fatal("deferred command ran during shutdown"); default: }
}

func TestTerminalOwnerCanKillProgram(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	result := make(chan error, 1)
	returned := make(chan struct{})
	go func() {
		result <- p.WithTerminal(func(context.Context, io.Reader, io.Writer) error {
			p.Kill()
			close(returned)
			return nil
		})
	}()
	terminalAwait(t, returned)
	if err := terminalAwait(t, result); !errors.Is(err, context.Canceled) {
		t.Fatalf("handoff error = %v", err)
	}
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramKilled) {
		t.Fatalf("program error = %v", err)
	}
}

type restorePanicRenderer struct {
	*nilRenderer
	starts int
}
func (r *restorePanicRenderer) start() {
	r.starts++
	if r.starts == 2 { panic("restore renderer") }
}

func TestExecRestorePanicUnlocksTerminalAndCleansUp(t *testing.T) {
	p := NewProgram(&terminalModel{raw: make(chan string, 1)}, WithInput(nil), WithOutput(io.Discard), WithoutSignalHandler())
	p.renderer = &restorePanicRenderer{nilRenderer: &nilRenderer{}}
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	cleaned := make(chan error, 1)
	p.Send(execMsg{
		cmd: &barrierExec{run: func() error { return nil }},
		fn: func(err error) Msg { cleaned <- err; return nil },
	})
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramPanic) {
		t.Fatalf("program error = %v", err)
	}
	if err := terminalAwait(t, cleaned); !errors.Is(err, ErrProgramPanic) {
		t.Fatalf("cleanup error = %v", err)
	}
}

func TestExecCallbackCanKillAndWait(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	callbackDone := make(chan struct{})
	p.Send(execMsg{
		cmd: &barrierExec{run: func() error { return nil }},
		fn: func(error) Msg {
			p.Kill()
			p.Wait()
			close(callbackDone)
			return nil
		},
	})
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramKilled) {
		t.Fatalf("program error = %v", err)
	}
	terminalAwait(t, callbackDone)
}

func TestExecCallbackTerminalPanicDoesNotDeadlock(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	panicked := make(chan any, 1)
	p.Send(execMsg{
		cmd: &barrierExec{run: func() error { return nil }},
		fn: func(error) Msg {
			defer func() { panicked <- recover() }()
			_ = p.WithTerminal(func(context.Context, io.Reader, io.Writer) error {
				panic("terminal callback failed")
			})
			return nil
		},
	})
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramPanic) {
		t.Fatalf("program error = %v", err)
	}
	if got := terminalAwait(t, panicked); got != "terminal callback failed" {
		t.Fatalf("panic = %v", got)
	}
}

func TestExecCanKillProgram(t *testing.T) {
	p, _, done, _ := terminalTestProgram(t)
	p.Send(execMsg{cmd: &barrierExec{run: func() error { p.Kill(); return nil }}})
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramKilled) {
		t.Fatalf("program error = %v", err)
	}
}

func TestTerminalSessionPreservesWithoutSignals(t *testing.T) {
	w := &terminalTestWriter{}
	p := NewProgram(&terminalModel{raw: make(chan string, 1)}, WithInput(nil), WithOutput(w), WithoutSignalHandler(), WithoutSignals())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	if err := p.WithTerminal(func(context.Context, io.Reader, io.Writer) error { return nil }); err != nil { t.Fatal(err) }
	if atomic.LoadUint32(&p.ignoreSignals) != 1 { t.Fatal("handoff re-enabled signals") }
	p.Quit()
	terminalAwait(t, done)
}

type releasePanicRenderer struct { *nilRenderer }
func (*releasePanicRenderer) flush(closing bool) error {
	if closing { panic("release flush") }
	return nil
}

func TestTerminalSessionAcceptedReleasePanicReturns(t *testing.T) {
	p := NewProgram(&terminalModel{raw: make(chan string, 1)}, WithInput(nil), WithOutput(io.Discard), WithoutSignalHandler())
	p.renderer = &releasePanicRenderer{&nilRenderer{}}
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	result := make(chan error, 1)
	go func() { result <- p.WithTerminal(func(context.Context, io.Reader, io.Writer) error { t.Error("owner unexpectedly invoked"); return nil }) }()
	if err := terminalAwait(t, result); !errors.Is(err, ErrProgramPanic) { t.Fatalf("handoff error = %v", err) }
	if err := terminalAwait(t, done); !errors.Is(err, ErrProgramPanic) { t.Fatalf("program error = %v", err) }
}
