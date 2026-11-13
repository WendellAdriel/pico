//go:build !linux

package store

func limitFileSize(uint64) {}
