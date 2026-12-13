//go:build linux

package tea

import (
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/charmbracelet/x/term"
	"github.com/creack/pty"
	"github.com/muesli/cancelreader"
)

func TestTerminalRestoreInputFailureRestoresCookedMode(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil { t.Fatal(err) }
	defer master.Close()
	defer slave.Close()
	original, err := term.GetState(slave.Fd())
	if err != nil { t.Fatal(err) }
	p := NewProgram(&terminalModel{raw: make(chan string, 1)}, WithInput(slave), WithOutput(io.Discard))
	if err := p.initTerminal(); err != nil { t.Fatal(err) }
	if err := p.releaseTerminal(false, true); err != nil { t.Fatal(err) }
	p.newInputReader = func(io.Reader) (cancelreader.CancelReader, error) { return nil, errors.New("reader setup failed") }
	if err := p.restoreTerminal(); err == nil { t.Fatal("expected input setup error") }
	actual, err := term.GetState(slave.Fd())
	if err != nil { t.Fatal(err) }
	if !reflect.DeepEqual(actual, original) { t.Fatal("terminal remained in raw mode after restore failure") }
}
