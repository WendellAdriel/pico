package store

import (
	"io/fs"
	"syscall"
)

// Status is what the store holds and how much disk it saves.
type Status struct {
	Packages int
	// Unused counts the package trees no live lease names.
	Unused int
	Files  int
	// DiskBytes is the space the store's content files take on disk, each file counted once.
	DiskBytes int64
	// ReusedBytes is the space hardlinks save: each content file's blocks times its links beyond the store's.
	ReusedBytes int64
	// Projects counts live leases by how their project got its files; StaleLeases counts removed projects.
	Projects    map[Mode]int
	StaleLeases int
	Entries     []EntryStatus
}

// EntryStatus is one package tree: its disk size, each file counted once, and how many projects lease it.
type EntryStatus struct {
	ID        string
	DiskBytes int64
	Projects  int
}

// Status reads the store without changing it. Callers that need a consistent picture hold the shared lock.
func (s *Store) Status() (Status, error) {
	status := Status{Projects: map[Mode]int{}}
	leases, err := s.Leases()
	if err != nil {
		return status, err
	}
	users := map[string]int{}
	for _, lease := range leases {
		if !lease.Live {
			status.StaleLeases++
			continue
		}
		status.Projects[lease.Mode]++
		for _, id := range lease.Indexes {
			users[id]++
		}
	}
	sizes := map[string]int64{}
	err = s.walkFiles(func(_, sum string, info fs.FileInfo) error {
		blocks, links := diskUse(info)
		status.Files++
		status.DiskBytes += blocks
		status.ReusedBytes += blocks * (links - 1)
		sizes[sum] = blocks
		return nil
	})
	if err != nil {
		return status, err
	}
	err = s.walkPackages(func(_ string, entry *Entry, _ fs.FileInfo) error {
		id := entry.ID()
		status.Packages++
		if users[id] == 0 {
			status.Unused++
		}
		seen := map[string]bool{}
		var bytes int64
		for _, f := range entry.Files {
			if f.Link == "" && !seen[f.SHA256] {
				seen[f.SHA256] = true
				bytes += sizes[f.SHA256]
			}
		}
		status.Entries = append(status.Entries, EntryStatus{ID: id, DiskBytes: bytes, Projects: users[id]})
		return nil
	}, func(string) error { return nil })
	return status, err
}

// diskUse is the space a file's blocks take and its link count, at least 1.
func diskUse(info fs.FileInfo) (int64, int64) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return info.Size(), 1
	}
	return st.Blocks * 512, max(int64(st.Nlink), 1) // #nosec G115 -- a link count is far below 2^63.
}
