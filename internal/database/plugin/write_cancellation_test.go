package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockedRequestWriter struct {
	started chan struct{}
	closed  chan struct{}
	once    sync.Once
	partial bool
}

func (w *blockedRequestWriter) Write([]byte) (int, error) {
	close(w.started)
	<-w.closed
	if w.partial {
		return 1, os.ErrDeadlineExceeded
	}
	return 0, os.ErrDeadlineExceeded
}

func (w *blockedRequestWriter) Close() error {
	w.once.Do(func() { close(w.closed) })
	return nil
}

func (w *blockedRequestWriter) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		w.once.Do(func() { close(w.closed) })
	}
	return nil
}

func cancellationTestClient(w deadlineWriter) *Client {
	return &Client{stdin: w, pending: make(map[uint64]*pendingCall), writeGate: make(chan struct{}, 1), done: make(chan struct{})}
}

func awaitCallError(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("call did not return")
		return nil
	}
}

func TestClientCancelWaitingForWriteGate(t *testing.T) {
	w := &blockedRequestWriter{started: make(chan struct{}), closed: make(chan struct{})}
	c := cancellationTestClient(w)
	c.writeGate <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "waiting", nil, nil) }()
	cancel()
	if err := awaitCallError(t, errCh); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want canceled", err)
	}
	<-c.writeGate
	select {
	case <-w.started:
		t.Fatal("canceled request was written")
	default:
	}
	c.mu.Lock()
	unusable, pending := c.unusable, len(c.pending)
	c.mu.Unlock()
	if unusable || pending != 0 {
		t.Fatalf("client unusable = %v, pending = %d", unusable, pending)
	}
}

type recordingRequestWriter struct {
	frames chan []byte
}

func (w *recordingRequestWriter) Write(frame []byte) (int, error) {
	w.frames <- append([]byte(nil), frame...)
	return len(frame), nil
}

func (w *recordingRequestWriter) Close() error                     { return nil }
func (w *recordingRequestWriter) SetWriteDeadline(time.Time) error { return nil }

type observedCancelContext struct {
	context.Context
	registered chan struct{}
	once       *sync.Once
}

func (c observedCancelContext) Value(any) any { return nil }

func (c observedCancelContext) AfterFunc(f func()) func() bool {
	stop := context.AfterFunc(c.Context, f)
	c.once.Do(func() { close(c.registered) })
	return stop
}

type shortRequestWriter struct{}

func (shortRequestWriter) Write(frame []byte) (int, error)  { return len(frame) - 1, nil }
func (shortRequestWriter) Close() error                     { return nil }
func (shortRequestWriter) SetWriteDeadline(time.Time) error { return nil }

func TestClientShortWriteTerminatesTransport(t *testing.T) {
	c := cancellationTestClient(shortRequestWriter{})
	err := c.Call(context.Background(), "short", nil, nil)
	if !IsTerminal(err) || !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("Call error = %v, want terminal short write", err)
	}
	if err := c.Call(context.Background(), "later", nil, nil); !IsTerminal(err) {
		t.Fatalf("later call error = %v, want terminal", err)
	}
}

func TestClientCancellationFollowsCompleteRequest(t *testing.T) {
	w := &recordingRequestWriter{frames: make(chan []byte, 2)}
	c := cancellationTestClient(w)
	parent, cancel := context.WithCancel(context.Background())
	ctx := observedCancelContext{Context: parent, registered: make(chan struct{}), once: &sync.Once{}}
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "operation", nil, nil) }()

	var first []byte
	select {
	case first = <-w.frames:
	case <-time.After(2 * time.Second):
		t.Fatal("request was not written")
	}
	select {
	case <-ctx.registered:
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation was not registered")
	}
	cancel()
	var second []byte
	select {
	case second = <-w.frames:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel notification was not written")
	}
	var req request
	var notification notification
	if err := json.Unmarshal(first, &req); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(second, &notification); err != nil {
		t.Fatal(err)
	}
	var params cancelParams
	if err := json.Unmarshal(notification.Params, &params); err != nil {
		t.Fatal(err)
	}
	if req.Method != "operation" || notification.Method != methodCancel || params.ID != req.ID {
		t.Fatalf("request = %s, notification = %s", first, second)
	}
	select {
	case err := <-errCh:
		t.Fatalf("call returned before plugin completed: %v", err)
	default:
	}
	deliverCanceled(t, c, req.ID)
	if err := awaitCallError(t, errCh); !errors.Is(err, ErrOutcomeUnknown) || errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want unknown outcome", err)
	}
}

func TestCancelTimeoutPreservesStashedResponse(t *testing.T) {
	w := &recordingRequestWriter{frames: make(chan []byte, 1)}
	c := cancellationTestClient(w)
	entry := &pendingCall{ch: make(chan callResult, 1), method: methodExecute}
	c.pending[1] = entry
	// dispatch stashes a complete response; the reader can be blocked on a
	// subsequent partial frame before it reaches flushDeliveries.
	if err := c.dispatch([]byte(`{"jsonrpc":"2.0","id":1,"result":{"rows_affected":1}}`)); err != nil {
		t.Fatal(err)
	}
	outcome := c.expireCall(1, entry, methodExecute, nil)
	var result struct {
		RowsAffected int `json:"rows_affected"`
	}
	if err := completedCall(context.Background(), methodExecute, &result, outcome); err != nil || result.RowsAffected != 1 {
		t.Fatalf("stashed response = %+v, error %v", result, err)
	}
	if c.unusable {
		t.Fatal("parsed response caused transport termination")
	}
	c.flushDeliveries()
	select {
	case <-entry.ch:
		t.Fatal("stashed response delivered twice")
	default:
	}
}

func TestCancelTimeoutPreservesDeliveredResponseAfterTransportFailure(t *testing.T) {
	w := &recordingRequestWriter{frames: make(chan []byte, 1)}
	c := cancellationTestClient(w)
	entry := &pendingCall{ch: make(chan callResult, 1), method: methodExecute}
	c.pending[1] = entry
	if err := c.dispatch([]byte(`{"jsonrpc":"2.0","id":1,"result":{"rows_affected":1}}`)); err != nil {
		t.Fatal(err)
	}
	c.flushDeliveries()
	c.terminal(errors.New("unrelated protocol failure"))
	outcome := c.expireCall(1, entry, methodExecute, nil)
	var result struct {
		RowsAffected int `json:"rows_affected"`
	}
	if err := completedCall(context.Background(), methodExecute, &result, outcome); err != nil || result.RowsAffected != 1 {
		t.Fatalf("delivered response = %+v, error %v", result, err)
	}
}

func deliverCanceled(t *testing.T, c *Client, id uint64) {
	t.Helper()
	frame, err := json.Marshal(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: RPCErrorCanceled, Message: "canceled"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.dispatch(frame); err != nil {
		t.Fatal(err)
	}
	c.flushDeliveries()
}

type completedRaceWriter struct {
	frames      chan []byte
	interrupted chan struct{}
	release     chan struct{}
	once        atomic.Bool
}

func (w *completedRaceWriter) Write(frame []byte) (int, error) {
	w.frames <- append([]byte(nil), frame...)
	if w.once.CompareAndSwap(false, true) {
		<-w.release
	}
	return len(frame), nil
}

func (w *completedRaceWriter) Close() error { return nil }

func (w *completedRaceWriter) SetWriteDeadline(deadline time.Time) error {
	if !deadline.IsZero() {
		close(w.interrupted)
	}
	return nil
}

func TestClientCancellationAfterCompleteFrameKeepsTransport(t *testing.T) {
	w := &completedRaceWriter{frames: make(chan []byte, 2), interrupted: make(chan struct{}), release: make(chan struct{})}
	c := cancellationTestClient(w)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "operation", nil, nil) }()
	var requestFrame []byte
	select {
	case requestFrame = <-w.frames:
	case <-time.After(2 * time.Second):
		t.Fatal("request not written")
	}
	cancel()
	select {
	case <-w.interrupted:
	case <-time.After(2 * time.Second):
		t.Fatal("write was not interrupted")
	}
	close(w.release)
	select {
	case frame := <-w.frames:
		var notification notification
		if err := json.Unmarshal(frame, &notification); err != nil || notification.Method != methodCancel {
			t.Fatalf("cancel frame = %s, error = %v", frame, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel notification not written")
	}
	var req request
	if err := json.Unmarshal(requestFrame, &req); err != nil {
		t.Fatal(err)
	}
	deliverCanceled(t, c, req.ID)
	if err := awaitCallError(t, errCh); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Call error = %v, want unknown outcome", err)
	}
	c.mu.Lock()
	unusable := c.unusable
	c.mu.Unlock()
	if unusable {
		t.Fatal("completed write terminated transport")
	}
}

func TestClientCancelZeroByteWrite(t *testing.T) {
	w := &blockedRequestWriter{started: make(chan struct{}), closed: make(chan struct{})}
	c := cancellationTestClient(w)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "blocked", nil, nil) }()
	select {
	case <-w.started:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not start")
	}
	cancel()
	err := awaitCallError(t, errCh)
	if interruptedWriteMayDeliver {
		if !IsTerminal(err) || !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Call error = %v, want unknown terminal outcome", err)
		}
	} else if !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v, want canceled", err)
	}
	c.mu.Lock()
	unusable, pending := c.unusable, len(c.pending)
	c.mu.Unlock()
	if unusable != interruptedWriteMayDeliver || pending != 0 {
		t.Fatalf("client unusable = %v, pending = %d; want unusable = %v, pending = 0", unusable, pending, interruptedWriteMayDeliver)
	}
}

func TestClassifyInterruptedWrite(t *testing.T) {
	for _, test := range []struct {
		name                      string
		started, mayDeliver       bool
		n                         int
		err, ctxErr               error
		wantUnsent, wantCancelled bool
	}{
		{"skipped on windows", false, true, 0, context.Canceled, context.Canceled, true, false},
		{"zero on windows", true, true, 0, os.ErrDeadlineExceeded, context.Canceled, false, true},
		{"zero on unix", true, false, 0, os.ErrDeadlineExceeded, context.Canceled, true, false},
		{"partial", true, false, 1, os.ErrDeadlineExceeded, context.Canceled, false, true},
		{"complete", true, true, 10, nil, context.Canceled, false, false},
		{"unrelated failure", true, true, 0, io.ErrClosedPipe, context.Canceled, false, false},
		{"not cancelled", true, true, 0, os.ErrDeadlineExceeded, nil, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			unsent, cancelled := classifyInterruptedWrite(test.started, test.n, 10, test.err, test.ctxErr, test.mayDeliver)
			if unsent != test.wantUnsent || cancelled != test.wantCancelled {
				t.Fatalf("unsent = %v, cancelled = %v; want %v, %v", unsent, cancelled, test.wantUnsent, test.wantCancelled)
			}
		})
	}
}

type observedPipeWriter struct {
	*os.File
	started chan struct{}
}

func (w *observedPipeWriter) Write(frame []byte) (int, error) {
	close(w.started)
	return w.File.Write(frame)
}

func TestClientCancelRealBlockedPipeWrite(t *testing.T) {
	reader, writer, err := pluginStdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	w := &observedPipeWriter{File: writer, started: make(chan struct{})}
	c := cancellationTestClient(w)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "blocked", strings.Repeat("x", 1<<20), nil) }()
	select {
	case <-w.started:
	case <-time.After(2 * time.Second):
		t.Fatal("pipe write did not start")
	}
	cancel()
	if err := awaitCallError(t, errCh); !errors.Is(err, context.Canceled) && !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("Call error = %v, want canceled or unknown outcome", err)
	}
}

func TestClientCancelBlockedWriteTerminatesTransport(t *testing.T) {
	w := &blockedRequestWriter{started: make(chan struct{}), closed: make(chan struct{}), partial: true}
	c := cancellationTestClient(w)
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- c.Call(ctx, "blocked", nil, nil) }()
	select {
	case <-w.started:
	case <-time.After(2 * time.Second):
		t.Fatal("write did not start")
	}
	other := make(chan error, 1)
	go func() { other <- c.Call(context.Background(), "other", nil, nil) }()
	cancel()
	if err := awaitCallError(t, errCh); !IsTerminal(err) || !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("blocked call error = %v, want unknown terminal outcome", err)
	}
	if err := awaitCallError(t, other); !IsTerminal(err) || errors.Is(err, context.Canceled) {
		t.Fatalf("concurrent call error = %v, want terminal without caller cancellation", err)
	}
	if err := c.Call(context.Background(), "later", nil, nil); !IsTerminal(err) || errors.Is(err, context.Canceled) {
		t.Fatalf("later call error = %v, want terminal without caller cancellation", err)
	}
}
