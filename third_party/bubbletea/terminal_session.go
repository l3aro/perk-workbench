package tea

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
)

type terminalRequest struct {
	result chan terminalResult
}

type terminalResult struct {
	session *terminalSession
	err error
}

type terminalSession struct {
	done chan struct{}
	restored chan error
}

// WithTerminal temporarily gives fn exclusive access to the program's input and
// output while the event loop continues processing messages. fn must stop and
// join all terminal I/O before returning, including when ctx is canceled.
// It must be called from a command or another goroutine, not from Update.
func (p *Program) WithTerminal(fn func(context.Context, io.Reader, io.Writer) error) error {
	req := terminalRequest{result: make(chan terminalResult, 1)}
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case p.terminalRequests <- req:
	}
	result := <-req.result
	if result.err != nil {
		return result.err
	}
	s := result.session
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				p.panicOccurred.Store(true)
				select {
				case p.errs <- ErrProgramPanic:
				default:
				}
				close(s.done)
				p.cancel()
				<-p.finished
				panic(r)
			}
			close(s.done)
		}()
		err = fn(p.ctx, p.input, p.output)
	}()
	select {
	case restoreErr := <-s.restored:
		return errors.Join(err, restoreErr)
	case <-p.ctx.Done():
		select {
		case restoreErr := <-s.restored:
			return errors.Join(err, restoreErr)
		default:
			return errors.Join(err, p.ctx.Err())
		}
	}
}

func sessionDone(s *terminalSession) <-chan struct{} {
	if s == nil {
		return nil
	}
	return s.done
}

func (p *Program) beginTerminalSession(req terminalRequest) *terminalSession {
	p.terminalMu.Lock()
	defer p.terminalMu.Unlock()
	defer func() {
		if r := recover(); r != nil {
			req.result <- terminalResult{err: ErrProgramPanic}
			panic(r)
		}
	}()
	if err := p.ctx.Err(); err != nil {
		req.result <- terminalResult{err: err}
		return nil
	}
	if p.terminalSession != nil || p.terminalReleased {
		req.result <- terminalResult{err: errors.New("bubbletea: terminal already in use")}
		return nil
	}
	signals := atomic.LoadUint32(&p.ignoreSignals)
	if err := p.releaseTerminal(false, true); err != nil {
		atomic.StoreUint32(&p.ignoreSignals, signals)
		select {
		case p.errs <- err:
		default:
		}
		p.cancel()
		req.result <- terminalResult{err: err}
		return nil
	}
	// Restore the application's signal policy so shutdown can cancel the owner.
	atomic.StoreUint32(&p.ignoreSignals, signals)
	s := &terminalSession{done: make(chan struct{}), restored: make(chan error, 1)}
	p.terminalSession = s
	req.result <- terminalResult{session: s}
	return s
}

func (p *Program) finishTerminalSession(s *terminalSession) {
	p.terminalMu.Lock()
	defer p.terminalMu.Unlock()
	if p.terminalSession != s {
		return
	}
	var err error
	if p.ctx.Err() == nil {
		err = p.restoreTerminal()
		if err != nil {
			select {
			case p.errs <- err:
			default:
			}
		}
	} else {
		err = p.ctx.Err()
	}
	p.terminalSession = nil
	s.restored <- err
	if err != nil && p.ctx.Err() == nil {
		p.cancel()
	}
}

func (p *Program) waitTerminalSession() {
	p.terminalMu.Lock()
	s := p.terminalSession
	p.terminalMu.Unlock()
	if s != nil {
		<-s.done
	}
}

// These messages write to the terminal or take it over. Defer them intact;
// batches and sequences still run normally and their results pass through here.
func terminalMessage(msg Msg) bool {
	switch msg.(type) {
	case SuspendMsg, execMsg, readClipboardMsg, setClipboardMsg,
		readPrimaryClipboardMsg, setPrimaryClipboardMsg, backgroundColorMsg,
		foregroundColorMsg, cursorColorMsg, terminalVersion,
		requestCapabilityMsg, requestCursorPosMsg, RawMsg, printLineMessage,
		clearScreenMsg:
		return true
	default:
		return false
	}
}
