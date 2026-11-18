package archive

import (
	"archive/zip"
	"bytes"
	"fmt"
	"hash/crc32"
	"strings"
	"testing"
)

// An archive large enough to spread over every worker extracts each file with its content and mode.
func TestLargeZipExtractsEveryFile(t *testing.T) {
	var entries []entry
	want := map[string]string{"pkg": "dir"}
	for d := range 20 {
		dir := fmt.Sprintf("pkg/d%d", d)
		want[dir] = "dir"
		for f := range 50 {
			e := entry{name: fmt.Sprintf("%s/f%d.php", dir, f), body: fmt.Sprintf("<?php // %d %d", d, f), method: zip.Deflate}
			kind := "file"
			if f%10 == 0 {
				e.mode, kind = 0o755, "exec"
			}
			entries = append(entries, e)
			want[e.name] = kind + " " + e.body
		}
	}
	dir, err := extract(t, "zip", writeZip(t, entries))
	if err != nil {
		t.Fatal(err)
	}
	assertTree(t, dir, want)
}

// When several entries are corrupt, the error is the first one's in archive order, whichever worker
// reaches it.
func TestZipReportsTheFirstCorruptEntry(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	raw := func(name string, method uint16, crc uint32, body string) {
		header := &zip.FileHeader{Name: name, Method: method, CRC32: crc, CompressedSize64: uint64(len(body)), UncompressedSize64: uint64(len(body))}
		header.SetMode(0o644)
		f, err := w.CreateRaw(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 1000 {
		body := fmt.Sprintf("file %d", i)
		switch i {
		case 10:
			raw(fmt.Sprintf("pkg/%d", i), zip.Store, crc32.ChecksumIEEE([]byte(body))+1, body)
		case 900:
			raw(fmt.Sprintf("pkg/%d", i), 99, crc32.ChecksumIEEE([]byte(body)), body)
		default:
			raw(fmt.Sprintf("pkg/%d", i), zip.Store, crc32.ChecksumIEEE([]byte(body)), body)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	file := writeFile(t, "a.zip", buf.Bytes())
	for range 20 {
		_, err := extract(t, "zip", file)
		if err == nil || !strings.Contains(err.Error(), zip.ErrChecksum.Error()) {
			t.Fatalf("error %v, want the checksum error of entry 10", err)
		}
	}
}
