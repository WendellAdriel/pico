//go:build !unix && !windows

package benchmarks

import (
	"errors"
	"os"
)

type fileID struct{ device, inode uint64 }

func maxRSSKB(*os.ProcessState) int64 { return 0 }

func allocation(string, os.FileInfo) (fileID, int64, error) {
	return fileID{}, 0, errors.New("disk measurement needs a Unix system")
}
