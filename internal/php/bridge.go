// Package php runs Pico's PHP bridge (decision 0004): a long-lived PHP host process that Go drives through
// length-prefixed JSON messages on a loopback socket, kept apart from the host's stdout and stderr so
// plugin output cannot corrupt the protocol. The host's PHP files live in bridge/ at the repository root.
package php

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"time"
)

const maxFrame = 64 << 20

// closeTimeout is how long a closing host may stay silent before it is killed.
const closeTimeout = 5 * time.Second

// Handler answers a call from the PHP host. It may call the host again through s while answering.
type Handler func(ctx context.Context, s *Session, params json.RawMessage) (any, error)

type Options struct {
	PHP    string
	Script string
	Args   []string
	// Ini are name=value settings passed with -d.
	Ini []string
	Dir string
	Env []string
	// Environ replaces the process environment that Env adds to, when it is not nil.
	Environ  []string
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Handlers map[string]Handler
	// StartTimeout bounds how long the host may take to connect back. Zero means 10 seconds.
	StartTimeout time.Duration
}

// RemoteError is an exception thrown in the PHP host, or an error returned by a Go handler.
type RemoteError struct {
	Class   string `json:"class"`
	Message string `json:"message"`
	// Code is the PHP exception's code.
	Code int `json:"code"`
}

func (e *RemoteError) Error() string { return e.Class + ": " + e.Message }

// ExitCode is Symfony's exit code for an exception: its code, 1 when that is 0 or less, at most 255.
func (e *RemoteError) ExitCode() int {
	if e.Code <= 0 {
		return 1
	}
	return min(e.Code, 255)
}

type message struct {
	ID     int64           `json:"id"`
	Type   string          `json:"type"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *RemoteError    `json:"error,omitempty"`
}

// Bridge is one running PHP host. Top-level calls from several goroutines are serialized.
type Bridge struct {
	mu      sync.Mutex
	session *Session
	cmd     *exec.Cmd
	exited  chan struct{}
	waitErr error
	// PHPVersion is reported by the host when it connects.
	PHPVersion string
}

// Session is the conversation with the host. Calls made through it nest inside the call being answered.
type Session struct {
	bridge   *Bridge
	conn     net.Conn
	handlers map[string]Handler
	nextID   int64
}

func Start(ctx context.Context, opts Options) (*Bridge, error) {
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer func() { _ = listener.Close() }()
	token, err := randomToken()
	if err != nil {
		return nil, err
	}

	// PHP reports fatal errors on stdout by default, where they would mix with plugin output.
	// The host outlives the start context, so Close and kill end it, not ctx.
	args := []string{"-d", "display_errors=stderr"}
	for _, setting := range opts.Ini {
		args = append(args, "-d", setting)
	}
	cmd := exec.Command(opts.PHP, append(append(args, opts.Script), opts.Args...)...) //nolint:noctx,gosec // PHP and the host script come from Pico's configuration.
	cmd.Dir = opts.Dir
	environ := opts.Environ
	if environ == nil {
		environ = os.Environ()
	}
	cmd.Env = append(append(environ, opts.Env...), "PICO_BRIDGE_ADDR="+listener.Addr().String(), "PICO_BRIDGE_TOKEN="+token)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = opts.Stdin, opts.Stdout, opts.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b := &Bridge{cmd: cmd, exited: make(chan struct{})}
	go func() {
		b.waitErr = cmd.Wait()
		close(b.exited)
	}()

	conn, err := accept(ctx, listener, b.exited, opts.StartTimeout)
	if err != nil {
		b.kill()
		return nil, b.exitError(err)
	}
	b.session = &Session{bridge: b, conn: conn, handlers: opts.Handlers}
	go func() {
		<-b.exited
		_ = conn.Close()
	}()

	var hello struct {
		Token string `json:"token"`
		PHP   string `json:"php"`
	}
	if err := readFrame(conn, &hello); err != nil || hello.Token != token {
		b.kill()
		return nil, b.exitError(errors.New("bridge host did not authenticate"))
	}
	b.PHPVersion = hello.PHP
	return b, nil
}

func accept(ctx context.Context, listener net.Listener, exited <-chan struct{}, timeout time.Duration) (net.Conn, error) {
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	type accepted struct {
		conn net.Conn
		err  error
	}
	result := make(chan accepted, 1)
	go func() {
		conn, err := listener.Accept()
		result <- accepted{conn, err}
	}()
	select {
	case r := <-result:
		return r.conn, r.err
	case <-exited:
		return nil, errors.New("bridge host exited before connecting")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(timeout):
		return nil, errors.New("bridge host did not connect in time")
	}
}

// Call invokes method on the host and decodes its result into result, unless result is nil.
// Cancelling ctx kills the host, which then cannot be used again.
func (b *Bridge) Call(ctx context.Context, method string, params, result any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.session.Call(ctx, method, params, result)
}

func (s *Session) Call(ctx context.Context, method string, params, result any) error {
	stop := context.AfterFunc(ctx, s.bridge.kill)
	defer stop()

	s.nextID++
	id := s.nextID
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if err := s.send(message{ID: id, Type: "call", Method: method, Params: encoded}); err != nil {
		return s.failure(ctx, err)
	}
	for {
		var msg message
		if err := readFrame(s.conn, &msg); err != nil {
			return s.failure(ctx, err)
		}
		switch {
		case msg.Type == "call":
			if err := s.answer(ctx, msg); err != nil {
				return s.failure(ctx, err)
			}
		case msg.ID != id:
			return fmt.Errorf("bridge protocol: reply %d while waiting for %d", msg.ID, id)
		case msg.Type == "error" && msg.Error == nil:
			return fmt.Errorf("bridge protocol: error reply %d without an error", msg.ID)
		case msg.Type == "error":
			return msg.Error
		case msg.Type == "result":
			if result == nil {
				return nil
			}
			return json.Unmarshal(msg.Result, result)
		default:
			return fmt.Errorf("bridge protocol: unknown message type %q", msg.Type)
		}
	}
}

func (s *Session) answer(ctx context.Context, call message) error {
	handler, ok := s.handlers[call.Method]
	if !ok {
		return s.send(message{ID: call.ID, Type: "error", Error: &RemoteError{Class: "Pico\\Bridge\\UnknownMethod", Message: "no Go handler for " + call.Method}})
	}
	value, err := handler(ctx, s, call.Params)
	if err != nil {
		// A handler returns a RemoteError to choose the exception the host throws.
		remote := &RemoteError{Class: "Pico\\Bridge\\GoError", Message: err.Error()}
		errors.As(err, &remote)
		return s.send(message{ID: call.ID, Type: "error", Error: remote})
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.send(message{ID: call.ID, Type: "result", Result: encoded})
}

// send writes a message frame. Params and Result come encoded and are copied in as they are: marshaling
// them again would re-check every byte, which costs tens of milliseconds for a large pool.
func (s *Session) send(msg message) error {
	params, result := msg.Params, msg.Result
	msg.Params, msg.Result = nil, nil
	head, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	frame := make([]byte, 4, 4+len(head)+len(params)+len(result)+20)
	frame = append(frame, head[:len(head)-1]...)
	if len(params) > 0 {
		frame = append(append(frame, `,"params":`...), params...)
	}
	if len(result) > 0 {
		frame = append(append(frame, `,"result":`...), result...)
	}
	frame = append(frame, '}')
	binary.BigEndian.PutUint32(frame, uint32(len(frame)-4)) // #nosec G115 -- encoded messages stay far below 4 GiB.
	_, err = s.conn.Write(frame)
	return err
}

// failure explains a broken conversation: cancellation, the host exiting, or a transport error.
func (s *Session) failure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.bridge.exitError(err)
}

func (b *Bridge) exitError(err error) error {
	select {
	case <-b.exited:
		if b.waitErr == nil {
			return errors.New("bridge host exited")
		}
		return fmt.Errorf("bridge host exited: %w", b.waitErr)
	case <-time.After(2 * time.Second):
		return err
	}
}

func (b *Bridge) kill() {
	if b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
}

// Close asks the host to exit, answers the calls its shutdown functions and destructors make, and returns how
// it exited, as exec.Cmd.Wait does. A host that stays silent for 5 seconds is killed, which is no error.
func (b *Bridge) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.session.finish() {
		select {
		case <-b.exited:
			return b.waitErr
		case <-time.After(closeTimeout):
		}
	}
	b.kill()
	<-b.exited
	return nil
}

// finish ends the host's serve loop and answers its calls until it disconnects. It reports whether the host
// stayed silent for too long instead.
func (s *Session) finish() (silent bool) {
	defer func() { _ = s.conn.Close() }()
	err := s.send(message{Type: "finish"})
	for err == nil {
		_ = s.conn.SetReadDeadline(time.Now().Add(closeTimeout))
		var msg message
		err = readFrame(s.conn, &msg)
		_ = s.conn.SetReadDeadline(time.Time{})
		if err == nil && msg.Type != "call" {
			return false
		}
		if err == nil {
			err = s.answer(context.Background(), msg)
		}
	}
	return errors.Is(err, os.ErrDeadlineExceeded)
}

func readFrame(r io.Reader, target any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return err
	}
	size := binary.BigEndian.Uint32(header[:])
	if size > maxFrame {
		return fmt.Errorf("bridge protocol: %d-byte frame exceeds the limit", size)
	}
	data := make([]byte, size)
	if _, err := io.ReadFull(r, data); err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func randomToken() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}
