package transport

import (
	"io"
	"sync"
	"time"
)

// stallWatch cancels a request that transfers nothing for the stall timeout, like curl's
// CURLOPT_LOW_SPEED_LIMIT of 1 byte per second over COMPOSER_HTTP_STALL_TIMEOUT.
type stallWatch struct {
	timeout time.Duration
	timer   *time.Timer
	mu      sync.Mutex
	stalled bool
}

func newStallWatch(timeout time.Duration, cancel func()) *stallWatch {
	s := &stallWatch{timeout: timeout}
	if timeout > 0 {
		s.timer = time.AfterFunc(timeout, func() {
			s.mu.Lock()
			s.stalled = true
			s.mu.Unlock()
			cancel()
		})
	}
	return s
}

func (s *stallWatch) progress() {
	if s.timer != nil && !s.fired() {
		s.timer.Reset(s.timeout)
	}
}

func (s *stallWatch) fired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stalled
}

func (s *stallWatch) stop() {
	if s.timer != nil {
		s.timer.Stop()
	}
}

type stallReader struct {
	r     io.Reader
	watch *stallWatch
}

func (s stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.watch.progress()
	}
	return n, err
}
