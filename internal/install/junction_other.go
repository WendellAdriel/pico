//go:build !windows

package install

import "errors"

func createJunction(string, string) error { return errors.New("junctions exist only on Windows") }

func isJunction(string) bool { return false }

func removeJunction(string) error { return errors.New("junctions exist only on Windows") }
