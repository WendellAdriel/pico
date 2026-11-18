//go:build !linux

package store

import (
	"os"
	"sync/atomic"
)

// noAnonymous is set on the first try, as this system has no unnamed files.
var noAnonymous atomic.Bool

func openAnonymous(string) (*os.File, error) {
	noAnonymous.Store(true)
	return nil, errNoAnonymous
}

func linkAnonymous(*os.File, string, string) error { return errNoAnonymous }
