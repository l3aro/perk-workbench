package tea

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"
)

type terminalTestWriter struct {
	mu sync.Mutex
	buf bytes.Buffer
	owned bool
	violation bool
}

func (w *terminalTestWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.owned { w.violation = true }
	return w.buf.Write(b)
}
func (w *terminalTestWriter) setOwned(v bool) {
	w.mu.Lock()
	w.owned = v
	w.mu.Unlock()
}
func (w *terminalTestWriter) snapshot() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String(), w.violation
}

type terminalPing chan struct{}
type terminalPanic struct{}
type terminalModel struct { raw chan string }
func (*terminalModel) Init() Cmd { return nil }
func (m *terminalModel) Update(msg Msg) (Model, Cmd) {
	switch msg := msg.(type) {
	case terminalPing: close(msg)
	case terminalPanic: panic("terminal test panic")
	case RawMsg: m.raw <- msg.Msg.(string)
	}
	return m, nil
}
func (*terminalModel) View() View { return NewView("terminal test") }

func terminalTestProgram(t *testing.T) (*Program, *terminalTestWriter, chan error, *terminalModel) {
	t.Helper()
	w := &terminalTestWriter{}
	m := &terminalModel{raw: make(chan string, 2)}
	p := NewProgram(m, WithInput(nil), WithOutput(w), WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	return p, w, done, m
}

func terminalAwait[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch: return v
	case <-time.After(5 * time.Second): t.Fatal("timed out waiting for terminal session"); var zero T; return zero
	}
}

func TestTerminalSessionDefersWritesAndKeepsEventLoopLive(t *testing.T) {
	p, w, done, m := terminalTestProgram(t)
	started, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- p.WithTerminal(func(ctx context.Context, in io.Reader, out io.Writer) error {
			w.setOwned(true)
			close(started)
			<-release
			w.setOwned(false)
			return nil
		})
	}()
	terminalAwait(t, started)
	p.Send(RawMsg{Msg: "deferred-terminal-output"})
	ping := make(terminalPing)
	p.Send(ping)
	terminalAwait(t, ping)
	select { case <-m.raw: t.Fatal("raw message processed during session"); default: }
	if _, violation := w.snapshot(); violation { t.Fatal("program wrote while terminal was owned") }
	close(release)
	if err := terminalAwait(t, result); err != nil { t.Fatal(err) }
	if got := terminalAwait(t, m.raw); got != "deferred-terminal-output" { t.Fatalf("raw message = %q", got) }
	p.Quit()
	if err := terminalAwait(t, done); err != nil { t.Fatal(err) }
	output, violation := w.snapshot()
	if violation { t.Fatal("program wrote while terminal was owned") }
	if !bytes.Contains([]byte(output), []byte("deferred-terminal-output")) { t.Fatal("deferred output was lost") }
}

func TestTerminalSessionShutdownAndPanicJoinOwner(t *testing.T) {
	for _, panicUpdate := range []bool{false, true} {
		t.Run(map[bool]string{false: "quit", true: "panic"}[panicUpdate], func(t *testing.T) {
			p, w, done, _ := terminalTestProgram(t)
			started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			result := make(chan error, 1)
			go func() {
				result <- p.WithTerminal(func(ctx context.Context, _ io.Reader, _ io.Writer) error {
					w.setOwned(true)
					close(started)
					<-ctx.Done()
					close(canceled)
					<-release
					w.setOwned(false)
					return ctx.Err()
				})
			}()
			terminalAwait(t, started)
			if panicUpdate { p.Send(terminalPanic{}) } else { p.Quit() }
			terminalAwait(t, canceled)
			select { case <-done: t.Fatal("program exited before owner returned"); default: }
			if _, violation := w.snapshot(); violation { t.Fatal("program wrote before owner returned") }
			close(release)
			if err := terminalAwait(t, result); !errors.Is(err, context.Canceled) { t.Fatalf("session error = %v", err) }
			err := terminalAwait(t, done)
			if panicUpdate && !errors.Is(err, ErrProgramPanic) { t.Fatalf("panic error = %v", err) }
			if _, violation := w.snapshot(); violation { t.Fatal("program wrote before owner returned") }
		})
	}
}
