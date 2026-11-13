package store

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"
)

const exportFormat = "pico-store-export"

// maxExportFile bounds one file read from an export, the same as the extraction limit.
const maxExportFile = 4 << 30

// Export writes the package trees, their files and their key records as a tar stream: files first, then
// indexes, then keys, so ImportExport can check each part against what came before.
func (s *Store) Export(w io.Writer, integrities []string) error {
	tw := tar.NewWriter(w)
	if err := writeTarFile(tw, exportFormat, []byte(FormatVersion)); err != nil {
		return err
	}
	wanted := map[string]bool{}
	var entries []*Entry
	written := map[string]bool{}
	for _, integrity := range sortedUnique(append([]string(nil), integrities...)) {
		entry, ok, err := s.Entry(integrity)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("the store has no package with integrity %s", integrity)
		}
		wanted[integrity] = true
		entries = append(entries, entry)
		for _, f := range entry.Files {
			if f.Link != "" || written[f.SHA256] {
				continue
			}
			written[f.SHA256] = true
			if err := s.exportFile(tw, f.SHA256); err != nil {
				return err
			}
		}
	}
	for _, entry := range entries {
		data, err := json.Marshal(entry)
		if err != nil {
			return err
		}
		if err := writeTarFile(tw, "packages/"+entry.Integrity, data); err != nil {
			return err
		}
	}
	err := s.walkKeys(func(record KeyRecord) error {
		if !wanted[record.Integrity] {
			return nil
		}
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		return writeTarFile(tw, "keys/"+hashName(record.Key), data)
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

func (s *Store) exportFile(tw *tar.Writer, sum string) error {
	f, err := os.Open(s.filePath(sum))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "files/" + sum, Mode: 0o644, Size: info.Size(), ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

func writeTarFile(tw *tar.Writer, name string, data []byte) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// ImportExport adds what Export wrote. Every file is rehashed, every index must match its integrity and
// name only files already received, and every key must name a received package. The caller holds the
// shared lock, so prune can't remove files before their index arrives.
func (s *Store) ImportExport(r io.Reader) error {
	tr := tar.NewReader(r)
	header, err := tr.Next()
	if err != nil || header.Name != exportFormat {
		return errors.New("not a Pico store export")
	}
	version, err := io.ReadAll(io.LimitReader(tr, 16))
	if err != nil || string(version) != FormatVersion {
		return fmt.Errorf("the export is store format %q, this Pico reads %s", version, FormatVersion)
	}
	packages := map[string]bool{}
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		kind, name, _ := strings.Cut(header.Name, "/")
		switch kind {
		case "files":
			err = s.importExportedFile(tr, name)
		case "packages":
			err = s.importExportedPackage(tr, name)
			packages[name] = err == nil
		case "keys":
			err = s.importExportedKey(tr, name, packages)
		default:
			err = fmt.Errorf("unexpected entry %q", header.Name)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", header.Name, err)
		}
	}
}

func (s *Store) importExportedFile(r io.Reader, sum string) error {
	if len(sum) != sha256.Size*2 || path.Base(sum) != sum {
		return errors.New("not a content hash")
	}
	temp, err := s.tempFile()
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(temp, h), io.LimitReader(r, maxExportFile))
	if err := errors.Join(copyErr, temp.Close()); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		return errors.New("the content does not match its hash")
	}
	return s.publishFile(temp.Name(), sum)
}

func (s *Store) importExportedPackage(r io.Reader, integrity string) error {
	var entry Entry
	if err := json.NewDecoder(io.LimitReader(r, maxExportFile)).Decode(&entry); err != nil {
		return err
	}
	if entry.Integrity != integrity || entry.treeHash() != integrity {
		return errors.New("the file list does not match the integrity value")
	}
	if err := entry.validate(); err != nil {
		return err
	}
	for _, f := range entry.Files {
		if f.Link != "" {
			continue
		}
		if ok, err := s.verifyFile(f.SHA256); err != nil || !ok {
			return fmt.Errorf("file %s is missing or changed", f.Path)
		}
	}
	target, err := s.packagePath(integrity)
	if err != nil {
		return err
	}
	return s.publishJSON(target, entry)
}

func (s *Store) importExportedKey(r io.Reader, name string, packages map[string]bool) error {
	var record KeyRecord
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&record); err != nil {
		return err
	}
	if hashName(record.Key) != name || !packages[record.Integrity] {
		return errors.New("the key names no package in the export")
	}
	if !record.Provenance.known() {
		return fmt.Errorf("unknown provenance %q", record.Provenance)
	}
	// The exporting machine's verification can't be checked here, so the key is trusted as computed only.
	return s.Remember(record.Key, record.Integrity, Computed)
}

func (s *Store) walkKeys(visit func(KeyRecord) error) error {
	return s.walkKeyFiles(func(_ string, record KeyRecord) error { return visit(record) })
}
