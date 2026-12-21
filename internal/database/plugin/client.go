package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Client is a bounded concurrent JSON-RPC client for one plugin child.
// Requests and cancel notifications share one write gate; responses are
// routed to pending calls by id; any protocol violation or child death
// terminates the client, failing every pending call.
type Client struct {
	cmd    *exec.Cmd
	stdin  deadlineWriter
	stdout io.Reader
	drain  *stderrDrain // bounded stderr retention for diagnostics

	writeGate chan struct{} // serializes complete frames on stdin

	mu       sync.Mutex
	pending  map[uint64]*pendingCall
	nextID   atomic.Uint64
	unusable bool
	err      error // terminal error delivered to callers
	waitErr  error // cmd.Wait error, joined into err after the reap
	done     chan struct{}
	plugin   string // host-known identity, set after initialize

	path         string        // canonical executable path
	pid          int           // child pid; 0 once reaped
	initDuration time.Duration // initialize RPC duration once Load completes
	running      bool          // child not yet reaped
	exitStatus   int           // exit code once reaped; -1 while running or signal-killed

	// protocolVersion is the perk/v1 version the child claimed at its
	// last successful initialize handshake; 0 before any handshake
	// succeeded.
	protocolVersion int

	closeOnce sync.Once
}

// pendingCall is one in-flight request.
type pendingCall struct {
	ch        chan callResult // buffered 1
	method    string
	stop      func() bool // context.AfterFunc cancel
	done      bool        // response received, result stashed
	cancelled bool        // caller canceled; the late response is discarded
	result    callResult  // stashed response, delivered at the read boundary
}

// callResult is the delivered outcome of one request.
type callResult struct {
	result json.RawMessage
	err    error
}

// deadlineWriter is the pollable write end of the plugin's stdin pipe.
type deadlineWriter interface {
	io.WriteCloser
	SetWriteDeadline(time.Time) error
}

// TerminalError marks a plugin-terminal failure: the child exited or
// the perk/v1 protocol died. Every pending call fails with it and later
// calls return it immediately, so callers can distinguish a dead
// transport from an operation error (plugin.Error). Detect with
// errors.As or the IsTerminal helper; the wrapped error's text is
// unchanged.
type TerminalError struct{ Err error }

func (e *TerminalError) Error() string { return e.Err.Error() }
func (e *TerminalError) Unwrap() error { return e.Err }

// IsTerminal reports whether err is a plugin-terminal failure (child
// exit or protocol death) rather than an operation error.
func IsTerminal(err error) bool {
	var terminal *TerminalError
	return errors.As(err, &terminal)
}

// wrapTerminal marks err as terminal, preserving its text. nil passes
// through as nil.
func wrapTerminal(err error) error {
	if err == nil {
		return nil
	}
	return &TerminalError{Err: err}
}

// spawn launches a plugin child. stderr is drained so the child can
// never block on a full stderr pipe, retaining a bounded newest tail
// for diagnostics; one reader goroutine serves responses.
func spawn(path string, args ...string) (*Client, error) {
	cmd := exec.Command(path, args...)
	childStdin, stdin, err := pluginStdinPipe()
	if err != nil {
		return nil, err
	}
	defer childStdin.Close()
	cmd.Stdin = childStdin
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, err
	}
	client := &Client{
		cmd:        cmd,
		stdin:      stdin,
		stdout:     stdout,
		drain:      &stderrDrain{},
		pending:    map[uint64]*pendingCall{},
		writeGate:  make(chan struct{}, 1),
		done:       make(chan struct{}),
		path:       path,
		pid:        cmd.Process.Pid,
		running:    true,
		exitStatus: -1,
	}
	go client.drain.run(stderr)
	go client.readLoop()
	return client, nil
}

// readFrame reads one newline-terminated frame, bounding the line at
// MaxFrameBytes. A line that does not fit is an oversized frame; io.EOF
// means the child closed stdout.
func readFrame(reader *bufio.Reader) ([]byte, error) {
	line, err := reader.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		return nil, fmt.Errorf("oversized frame: line exceeds %d bytes without a newline", MaxFrameBytes)
	}
	if err != nil {
		return nil, err
	}
	return line, nil
}

// readLoop owns the response stream until EOF or a protocol violation.
// Responses are stashed by dispatch and flushed only when no further
// frames are buffered, so a caller can never observe a result before the
// reader has processed every frame that arrived with it (a duplicate
// response in the same write batch is therefore always terminal before
// the first response is delivered). Pending calls are failed before any
// reap work, so a stuck child can never delay them; the reap's wait error
// is joined into the terminal error afterwards.
func (c *Client) readLoop() {
	defer close(c.done)
	reader := bufio.NewReaderSize(c.stdout, MaxFrameBytes)
	var readErr error
	for {
		frame, err := readFrame(reader)
		if err != nil {
			readErr = err
			break
		}
		if err := c.dispatch(frame); err != nil {
			readErr = err
			break
		}
		if reader.Buffered() == 0 {
			c.flushDeliveries()
		}
	}
	// Mark unusable and fail every pending call before stopping the
	// child: callers must never wait on a reap.
	c.mu.Lock()
	alreadyTerminal := c.unusable
	c.mu.Unlock()
	if !errors.Is(readErr, io.EOF) {
		// Protocol violation: signal the child before terminal() closes its
		// stdin. Closing stdin first lets a well-behaved child observe EOF and
		// exit 0 before the signal lands, losing the signal-killed status.
		_ = c.cmd.Process.Kill()
	}
	c.terminal(readErr)
	waitErr := c.cmd.Wait()
	c.mu.Lock()
	c.waitErr = waitErr
	// Keep the first terminal cause: a close of stdout by Call after a
	// timeout/cancel must not replace the terminal error with the pipe
	// read error it provokes.
	if !alreadyTerminal && (waitErr != nil || !errors.Is(readErr, io.EOF)) {
		c.err = wrapTerminal(errors.Join(readErr, waitErr))
	}
	c.pid = 0
	c.running = false
	c.exitStatus = exitStatus(waitErr)
	c.mu.Unlock()
}

// exitStatus maps a cmd.Wait error to the child's exit status: the exit
// code for a normal exit (0 for a clean one), -1 while unknown (not yet
// reaped) or when the child was killed by a signal.
func exitStatus(waitErr error) int {
	if waitErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

// dispatch routes one response frame to its pending call, stashing the
// result until the read boundary. Any protocol violation is terminal and
// returned as an error; the terminal state is set atomically inside the
// critical section so no caller can observe a stale result.
func (c *Client) dispatch(frame []byte) error {
	// Frames are UTF-8 NDJSON; encoding/json would silently substitute
	// invalid bytes, so the check happens up front and is terminal.
	if !utf8.Valid(frame) {
		return fmt.Errorf("malformed response frame: invalid UTF-8")
	}
	var resp response
	if err := json.Unmarshal(frame, &resp); err != nil {
		return fmt.Errorf("malformed response frame: %w", err)
	}
	if resp.JSONRPC != "2.0" {
		return fmt.Errorf("response with jsonrpc %q, want \"2.0\"", resp.JSONRPC)
	}
	c.mu.Lock()
	entry, ok := c.pending[resp.ID]
	if !ok {
		// Unknown id: fabricated by the plugin, or a duplicate after the
		// entry completed — both terminal.
		c.terminalLocked(fmt.Errorf("response for unknown request id %d", resp.ID))
		c.mu.Unlock()
		return errors.New("terminal: unknown response id")
	}
	if entry.done {
		c.terminalLocked(fmt.Errorf("duplicate response for request id %d", resp.ID))
		c.mu.Unlock()
		return errors.New("terminal: duplicate response")
	}
	entry.done = true
	if entry.stop != nil {
		entry.stop()
	}
	if resp.Error != nil {
		entry.result = callResult{err: rpcErrorToGoError(entry.method, c.plugin, resp.Error)}
	} else {
		entry.result = callResult{result: resp.Result}
	}
	c.mu.Unlock()
	return nil
}

// flushDeliveries delivers every stashed response to its pending call.
func (c *Client) flushDeliveries() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, entry := range c.pending {
		if entry.done {
			delete(c.pending, id)
			entry.ch <- entry.result // nonblocking: buffered 1
		}
	}
}

// SetPlugin records the plugin's self-claimed identity once the
// initialize handshake succeeds. The Loader calls it so operation errors
// carry host-known provenance; protocol behavior never depends on it.
// Safe to call any time; the last write wins.
func (c *Client) SetPlugin(name string) {
	c.mu.Lock()
	c.plugin = name
	c.mu.Unlock()
}

// ErrOutcomeUnknown indicates that a sent plugin mutation may have completed
// even though the plugin did not report its outcome.
var ErrOutcomeUnknown = errors.New("plugin operation outcome unknown")

// Call waits for a sent request to complete, even after cancellation. An
// unresponsive plugin is terminated and reaped rather than left using a
// session after the caller returns.
func (c *Client) Call(ctx context.Context, method string, params any, result any) error {
	err := c.call(ctx, method, params, result)
	if IsTerminal(err) && c.cmd != nil {
		_ = c.cmd.Process.Kill()
		if stdout, ok := c.stdout.(io.Closer); ok {
			_ = stdout.Close()
		}
		<-c.done
	}
	return err
}

// A legacy plugin can return a cancellation error after committing a write.
// Reads may report cancellation normally; mutations must report uncertainty.
func pluginReadOnly(method string) bool {
	switch method {
	case methodInitialize, methodBuildTarget, methodExecuteReadOnly, methodValidate, methodListSchema,
		methodTableInfo, methodListIndexes, methodListForeignKeys, methodListReferencingForeignKeys,
		methodListForeignKeysAll, methodListIndexesAll, methodBrowseTable, methodWorkspaceView, methodExplainOptions, methodQueryConfirmation:
		return true
	default:
		return false
	}
}

func completedCall(ctx context.Context, method string, result any, delivered callResult) error {
	if delivered.err != nil {
		if !pluginReadOnly(method) && IsTerminal(delivered.err) {
			return fmt.Errorf("%w: %w", ErrOutcomeUnknown, delivered.err)
		}
		if !pluginReadOnly(method) && (ctx.Err() != nil || errors.Is(delivered.err, context.Canceled) || errors.Is(delivered.err, context.DeadlineExceeded)) {
			return fmt.Errorf("%w: %v", ErrOutcomeUnknown, delivered.err)
		}
		return delivered.err
	}
	if err := json.Unmarshal(delivered.result, result); err != nil {
		if !pluginReadOnly(method) {
			return fmt.Errorf("%w: %s: decoding result: %v", ErrOutcomeUnknown, method, err)
		}
		return fmt.Errorf("%s: decoding result: %w", method, err)
	}
	return nil
}

func (c *Client) call(ctx context.Context, method string, params any, result any) error {
	c.mu.Lock()
	if c.unusable {
		err := c.err
		c.mu.Unlock()
		return err
	}
	id := c.nextID.Add(1)
	entry := &pendingCall{ch: make(chan callResult, 1), method: method}
	c.pending[id] = entry
	c.mu.Unlock()

	frame, err := c.marshalRequest(id, method, params)
	if err != nil {
		c.dropPending(id)
		return fmt.Errorf("%s: %w", method, err)
	}

	// Waiting for another frame must not make cancellation wait for it.
	select {
	case c.writeGate <- struct{}{}:
	case <-ctx.Done():
		c.dropPending(id)
		return ctx.Err()
	case delivered := <-entry.ch:
		return delivered.err
	}
	if err := ctx.Err(); err != nil {
		<-c.writeGate
		c.dropPending(id)
		return err
	}
	c.mu.Lock()
	if c.unusable {
		err := c.err
		c.mu.Unlock()
		<-c.writeGate
		return err
	}
	c.mu.Unlock()

	// Interrupt a blocked pipe write without closing the transport. Framing
	// remains usable only when the platform and result prove no partial write.
	type writeResult struct {
		err       error
		unsent    bool
		cancelled bool
	}
	written := make(chan writeResult, 1)
	var writeMu sync.Mutex
	writeDone := false
	deadlineSet := false
	stopWriteCancel := context.AfterFunc(ctx, func() {
		writeMu.Lock()
		defer writeMu.Unlock()
		if writeDone {
			return
		}
		if err := c.stdin.SetWriteDeadline(time.Now()); err != nil {
			c.terminal(fmt.Errorf("%s: interrupting request write: %w", method, err))
			return
		}
		deadlineSet = true
	})
	go func() {
		var n int
		var err error
		started := false
		if ctx.Err() == nil {
			started = true
			n, err = c.stdin.Write(frame)
		} else {
			err = ctx.Err()
		}

		writeMu.Lock()
		writeDone = true
		stopWriteCancel()
		if deadlineSet {
			if resetErr := c.stdin.SetWriteDeadline(time.Time{}); resetErr != nil {
				c.terminal(fmt.Errorf("%s: resetting request write deadline: %w", method, resetErr))
			}
		}
		unsent, cancelled := classifyInterruptedWrite(started, n, len(frame), err, ctx.Err(), interruptedWriteMayDeliver)
		if !unsent && err == nil && n != len(frame) {
			err = io.ErrShortWrite
		}
		if !unsent && err != nil {
			if cancelled {
				c.terminal(fmt.Errorf("%s: request write interrupted (reported %d bytes): %w", method, n, io.ErrShortWrite))
			} else {
				c.terminal(fmt.Errorf("%s: writing request: %w", method, err))
			}
		}
		writeMu.Unlock()
		<-c.writeGate
		written <- writeResult{err: err, unsent: unsent, cancelled: cancelled}
	}()
	select {
	case outcome := <-written:
		if outcome.unsent {
			c.dropPending(id)
			return ctx.Err()
		}
		if outcome.cancelled {
			c.mu.Lock()
			err := c.err
			c.mu.Unlock()
			return completedCall(ctx, method, result, callResult{err: err})
		}
		err = outcome.err
	case delivered := <-entry.ch:
		return completedCall(ctx, method, result, delivered)
	}
	if err != nil {
		c.mu.Lock()
		err = c.err
		c.mu.Unlock()
		return completedCall(ctx, method, result, callResult{err: err})
	}

	// Register cancellation only after the complete request is on the wire.
	// dispatch and terminal synchronize with this assignment via c.mu.
	c.mu.Lock()
	if !entry.done && !c.unusable {
		entry.stop = context.AfterFunc(ctx, func() { c.cancel(id, entry) })
	}
	c.mu.Unlock()

	select {
	case delivered := <-entry.ch:
		return completedCall(ctx, method, result, delivered)
	case <-ctx.Done():
	}
	timer := time.NewTimer(shortCallTimeout)
	defer timer.Stop()
	select {
	case delivered := <-entry.ch:
		return completedCall(ctx, method, result, delivered)
	case <-timer.C:
		return completedCall(ctx, method, result, c.expireCall(id, entry, method, ctx.Err()))
	}
}

// expireCall decides atomically with dispatch whether cancellation actually
// timed out. A parsed response may be stashed while the reader waits for
// another partial frame; it has completed even though it is not delivered.
func (c *Client) expireCall(id uint64, entry *pendingCall, method string, ctxErr error) callResult {
	c.mu.Lock()
	// flushDeliveries may have queued this result before an unrelated
	// protocol failure marked the shared client unusable.
	select {
	case result := <-entry.ch:
		c.mu.Unlock()
		return result
	default:
	}
	if entry.done && !c.unusable {
		if c.pending[id] == entry {
			delete(c.pending, id)
			result := entry.result
			c.mu.Unlock()
			return result
		}
		c.mu.Unlock()
		return <-entry.ch
	}
	timeoutErr := fmt.Errorf("%s: plugin did not finish canceled request", method)
	if ctxErr != nil {
		timeoutErr = fmt.Errorf("%s: plugin did not finish canceled request: %w", method, ctxErr)
	}
	c.terminalLocked(timeoutErr)
	err := c.err
	c.mu.Unlock()
	_ = c.stdin.Close()
	return callResult{err: err}
}

// classifyInterruptedWrite distinguishes frames definitely not sent from
// interrupted writes that could have left a partial frame on the stream.
func classifyInterruptedWrite(started bool, n, frameLen int, err, ctxErr error, mayDeliver bool) (unsent, cancelled bool) {
	if ctxErr == nil {
		return false, false
	}
	if !started {
		return true, false
	}
	if n == 0 && errors.Is(err, os.ErrDeadlineExceeded) && !mayDeliver {
		return true, false
	}
	if n < frameLen && (n > 0 || mayDeliver) && (err == nil || errors.Is(err, os.ErrDeadlineExceeded)) {
		return false, true
	}
	return false, false
}

// marshalRequest builds one complete request frame.
func (c *Client) marshalRequest(id uint64, method string, params any) ([]byte, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("marshaling params: %w", err)
	}
	frame, err := json.Marshal(request{JSONRPC: "2.0", ID: id, Method: method, Params: raw})
	if err != nil {
		return nil, fmt.Errorf("marshaling request: %w", err)
	}
	return append(frame, '\n'), nil
}

// dropPending removes a request whose frame never reached the plugin.
func (c *Client) dropPending(id uint64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

// cancel marks the entry canceled and notifies the plugin. It runs in
// the request's context.AfterFunc goroutine.
func (c *Client) cancel(id uint64, entry *pendingCall) {
	c.mu.Lock()
	if entry.done || entry.cancelled {
		c.mu.Unlock()
		return // completed, or already canceled
	}
	entry.cancelled = true
	_, inFlight := c.pending[id]
	c.mu.Unlock()
	if !inFlight {
		// The request never reached the wire; there is nothing to cancel
		// (and a stray cancel would confuse the plugin).
		return
	}
	c.writeCancel(id)
}

// writeCancel sends a perk/v1/cancel notification under the write gate.
func (c *Client) writeCancel(id uint64) {
	raw, err := json.Marshal(cancelParams{ID: id})
	if err != nil {
		return
	}
	frame, err := json.Marshal(notification{JSONRPC: "2.0", Method: methodCancel, Params: raw})
	if err != nil {
		return
	}
	frame = append(frame, '\n')
	select {
	case c.writeGate <- struct{}{}:
	case <-c.done:
		return
	}
	n, err := c.stdin.Write(frame)
	if err == nil && n != len(frame) {
		err = io.ErrShortWrite
	}
	if err != nil {
		c.terminal(fmt.Errorf("writing cancel notification: %w", err))
	}
	<-c.writeGate
}

// terminal marks the client unusable, fails every pending call, stops all
// AfterFuncs, and closes the child's stdin. Callers wake with the
// terminal error; the reap and its wait error happen afterwards in
// readLoop.
func (c *Client) terminal(err error) {
	c.mu.Lock()
	c.terminalLocked(err)
	c.mu.Unlock()
	_ = c.stdin.Close()
}

// terminalLocked is terminal with c.mu held. It runs inside the dispatch
// critical section for protocol violations, so the terminal state is
// visible to every caller before any of them can run.
func (c *Client) terminalLocked(err error) {
	if c.unusable {
		return
	}
	c.unusable = true
	c.err = wrapTerminal(err)
	for _, entry := range c.pending {
		if entry.stop != nil {
			entry.stop()
		}
		// Deliver the wrapped error: in-flight callers must see the
		// terminal marker too, so a child killed mid-operation is
		// indistinguishable from a later call on the dead client.
		entry.ch <- callResult{err: c.err} // nonblocking: buffered 1
	}
	c.pending = make(map[uint64]*pendingCall)
}

// Close shuts the child down: stdin closes (EOF), the reader is given up
// to 5 seconds to reap the process, then the process is killed and reaped
// forcibly. Idempotent — the second call returns nil. Pending calls fail
// with the terminal error. Safe after the child already exited.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		_ = c.stdin.Close()
		select {
		case <-c.done:
		case <-time.After(5 * time.Second):
			_ = c.cmd.Process.Kill()
			<-c.done
		}
		c.mu.Lock()
		c.unusable = true
		if c.err == nil {
			c.err = wrapTerminal(errors.New("perk/v1: client closed"))
		}
		c.mu.Unlock()
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.waitErr
}
