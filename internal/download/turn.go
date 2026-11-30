package download

import (
	"context"
	"sync"
)

// turn orders what parallel downloads announce: each waits for the download before it, so the lines and
// the pre-file-download events come in operation order, as Composer's sequential download calls make them.
type turn struct {
	wait <-chan struct{}
	done func()
	once sync.Once
}

type turnKey struct{}

// WithTurn gives a download its place: it waits for wait to close before announcing itself and calls done
// once it has. done must be safe to call more than once.
func WithTurn(ctx context.Context, wait <-chan struct{}, done func()) context.Context {
	return context.WithValue(ctx, turnKey{}, &turn{wait: wait, done: done})
}

// turnTaken waits for the download's turn and returns the function that ends it. Without a turn it
// returns at once.
func turnTaken(ctx context.Context) func() {
	t, _ := ctx.Value(turnKey{}).(*turn)
	if t == nil {
		return func() {}
	}
	t.once.Do(func() {
		if t.wait != nil {
			select {
			case <-t.wait:
			case <-ctx.Done():
			}
		}
	})
	return t.done
}
