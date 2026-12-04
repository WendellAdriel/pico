package store

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

const exportFormat = "pico-store-export"

// maxExportFile bounds one file read from an export, the same as the extraction limit.
const maxExportFile = 4 << 30

// ExportReport counts what Export wrote. Bytes is the content files' size.
type ExportReport struct {
	Packages, Files int
	Bytes           int64
}

// ImportReport counts the packages ImportExport received, and how many the store did not have yet.
type ImportReport struct {
	Packages, New int
}

// CredentialError means an export holds a key record with credentials, which import refuses. URL is the
// download URL without them, and Kind names what it carried.
type CredentialError struct {
	URL, Kind string
}

func (e *CredentialError) Error() string {
	return "the key for " + e.URL + " carries " + e.Kind
}

// Export writes the package trees, their files and their key records as a tar stream: files first, then
// indexes, then keys, so ImportExport can check each part against what came before. Key records lose any
// credentials an older Pico recorded; leases, locks and caches never go in.
func (s *Store) Export(w io.Writer, ids []string) (ExportReport, error) {
	var report ExportReport
	tw := tar.NewWriter(w)
	if err := writeTarFile(tw, exportFormat, []byte(FormatVersion)); err != nil {
		return report, err
	}
	wanted := map[string]bool{}
	var entries []*Entry
	written := map[string]bool{}
	for _, id := range sortedUnique(append([]string(nil), ids...)) {
		entry, ok, err := s.Entry(id)
		if err != nil {
			return report, err
		}
		if !ok {
			return report, fmt.Errorf("the store has no package %s", id)
		}
		wanted[id] = true
		entries = append(entries, entry)
		for _, f := range entry.Files {
			if f.Link != "" || written[f.SHA256] {
				continue
			}
			written[f.SHA256] = true
			size, err := s.exportFile(tw, f.SHA256)
			if err != nil {
				return report, err
			}
			report.Files++
			report.Bytes += size
		}
	}
	for _, entry := range entries {
		data, err := json.Marshal(entry)
		if err != nil {
			return report, err
		}
		if err := writeTarFile(tw, "packages/"+entry.ID(), data); err != nil {
			return report, err
		}
		report.Packages++
	}
	keys := map[string]bool{}
	err := s.walkKeys(func(record KeyRecord) error {
		record.Key = cleanKey(record.Key)
		if !wanted[record.Index] || keys[record.Key] {
			return nil
		}
		keys[record.Key] = true
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		return writeTarFile(tw, "keys/"+hashName(record.Key), data)
	})
	if err != nil {
		return report, err
	}
	return report, tw.Close()
}

func (s *Store) exportFile(tw *tar.Writer, sum string) (int64, error) {
	f, err := os.Open(s.filePath(sum))
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := tw.WriteHeader(&tar.Header{Name: "files/" + sum, Mode: 0o644, Size: info.Size(), ModTime: time.Unix(0, 0)}); err != nil {
		return 0, err
	}
	_, err = io.Copy(tw, f)
	return info.Size(), err
}

func writeTarFile(tw *tar.Writer, name string, data []byte) error {
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), ModTime: time.Unix(0, 0)}); err != nil {
		return err
	}
	_, err := tw.Write(data)
	return err
}

// ImportExport adds what Export wrote. Every file is rehashed, every index must match its integrity and
// name only files already received, and every key must name a received package. Keys are recorded only
// after the whole export checked out, and none when one carries credentials. The caller holds the shared
// lock, so prune can't remove files before their index arrives.
func (s *Store) ImportExport(r io.Reader) (ImportReport, error) {
	var report ImportReport
	tr := tar.NewReader(r)
	header, err := tr.Next()
	if err != nil || header.Name != exportFormat {
		return report, errors.New("not a Pico store export")
	}
	version, err := io.ReadAll(io.LimitReader(tr, 16))
	if err != nil || string(version) != FormatVersion {
		return report, fmt.Errorf("the export is store format %q, this Pico reads %s", version, FormatVersion)
	}
	packages := map[string]bool{}
	var keys []KeyRecord
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return report, err
		}
		kind, name, _ := strings.Cut(header.Name, "/")
		switch kind {
		case "files":
			err = s.importExportedFile(tr, name)
		case "packages":
			var added bool
			added, err = s.importExportedPackage(tr, name)
			packages[name] = err == nil
			if err == nil {
				report.Packages++
				if added {
					report.New++
				}
			}
		case "keys":
			var record KeyRecord
			record, err = readExportedKey(tr, name, packages)
			keys = append(keys, record)
		default:
			err = fmt.Errorf("unexpected entry %q", header.Name)
		}
		if err != nil {
			if _, ok := errors.AsType[*CredentialError](err); ok {
				return report, err
			}
			return report, fmt.Errorf("%s: %w", header.Name, err)
		}
	}
	for _, record := range keys {
		// The exporting machine's verification can't be checked here, so the key is trusted as computed only.
		if err := s.Remember(record.Key, record.Index, Computed); err != nil {
			return report, err
		}
	}
	return report, nil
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

// importExportedPackage publishes one package index and reports whether the store lacked it.
func (s *Store) importExportedPackage(r io.Reader, id string) (bool, error) {
	var entry Entry
	if err := json.NewDecoder(io.LimitReader(r, maxExportFile)).Decode(&entry); err != nil {
		return false, err
	}
	if entry.ID() != id || entry.treeHash() != entry.Integrity {
		return false, errors.New("the file list does not match the integrity value")
	}
	if err := entry.validate(); err != nil {
		return false, err
	}
	for _, f := range entry.Files {
		if f.Link != "" {
			continue
		}
		if ok, err := s.verifyFile(f.SHA256); err != nil || !ok {
			return false, fmt.Errorf("file %s is missing or changed", f.Path)
		}
	}
	target, err := s.packagePath(id)
	if err != nil {
		return false, err
	}
	_, statErr := os.Stat(target)
	return errors.Is(statErr, fs.ErrNotExist), s.publishJSON(target, entry)
}

// readExportedKey reads and checks one key record without recording it.
func readExportedKey(r io.Reader, name string, packages map[string]bool) (KeyRecord, error) {
	var record KeyRecord
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&record); err != nil {
		return record, err
	}
	if hashName(record.Key) != name || !packages[record.Index] {
		return record, errors.New("the key names no package in the export")
	}
	if !record.Provenance.known() {
		return record, fmt.Errorf("unknown provenance %q", record.Provenance)
	}
	if cleanKey(record.Key) != record.Key {
		return record, credentialError(record.Key)
	}
	return record, nil
}

func (s *Store) walkKeys(visit func(KeyRecord) error) error {
	return s.walkKeyFiles(func(_ string, record KeyRecord) error { return visit(record) }, func(string) error { return nil })
}
