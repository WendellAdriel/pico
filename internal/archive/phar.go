package archive

import (
	"bytes"
	"compress/bzip2"
	"compress/flate"
	"crypto/md5"  // #nosec G501 -- phar signatures name the algorithm; Pico only checks them.
	"crypto/sha1" // #nosec G505 -- same as md5.
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"strings"
)

const (
	pharSignatureFlag = 0x10000
	pharEntryGzip     = 0x1000
	pharEntryBzip2    = 0x2000
	pharPermMask      = 0x1ff
)

var pharSignatures = map[uint32]struct {
	name string
	new  func() hash.Hash
}{
	0x1: {"MD5", md5.New},
	0x2: {"SHA-1", sha1.New},
	0x3: {"SHA256", sha256.New},
	0x4: {"SHA512", sha512.New},
}

// isPharInternal reports whether an entry is phar's own metadata, which extractTo never writes.
func isPharInternal(name string) bool {
	name = strings.TrimPrefix(name, "./")
	return name == ".phar" || strings.HasPrefix(name, ".phar/")
}

// extractPhar is PharDownloader: Phar::extractTo with overwrite. Zip and tar based phars use those
// readers; the native format is parsed here, with its signature and CRCs checked as phar does.
func extractPhar(file string, t *tree) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if info.Size() > t.limits.MaxBytes {
		return fmt.Errorf("%w: more than %d bytes", ErrLimit, t.limits.MaxBytes)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return extractZip(Request{Package: file, File: file}, t)
	}
	if isTar(data) {
		return extractTar(file, t)
	}
	return extractNativePhar(file, data, t)
}

func isTar(data []byte) bool {
	return bytes.HasPrefix(data, []byte{0x1f, 0x8b}) || bytes.HasPrefix(data, []byte("BZh")) ||
		(len(data) > 262 && bytes.Equal(data[257:262], []byte("ustar")))
}

type pharEntry struct {
	name             string
	size, compressed uint32
	crc, flags       uint32
}

func extractNativePhar(file string, data []byte, t *tree) error {
	broken := func(what string) error { return fmt.Errorf("internal corruption of phar \"%s\" (%s)", file, what) }
	token := []byte("__HALT_COMPILER();")
	halt := bytes.Index(data, token)
	if halt < 0 {
		return fmt.Errorf("phar \"%s\" is not a valid phar archive", file)
	}
	offset := halt + len(token)
	if rest := data[offset:]; len(rest) >= 3 && (rest[0] == ' ' || rest[0] == '\n') && rest[1] == '?' && rest[2] == '>' {
		offset += 3
		if bytes.HasPrefix(data[offset:], []byte("\r\n")) {
			offset += 2
		} else if bytes.HasPrefix(data[offset:], []byte("\n")) {
			offset++
		}
	}
	r := &pharReader{data: data, pos: offset}
	manifestLen := r.u32()
	manifestEnd := r.pos + int(manifestLen)
	count := r.u32()
	r.skip(2) // API version
	flags := r.u32()
	r.skip(int(r.u32())) // alias
	r.skip(int(r.u32())) // metadata
	if r.err != nil || manifestEnd > len(data) {
		return broken("truncated manifest")
	}
	entries := make([]pharEntry, 0, min(int(count), len(data)))
	for range count {
		e := pharEntry{name: string(r.bytes(int(r.u32())))}
		e.size = r.u32()
		r.skip(4) // timestamp
		e.compressed, e.crc, e.flags = r.u32(), r.u32(), r.u32()
		r.skip(int(r.u32())) // metadata
		if r.err != nil || r.pos > manifestEnd {
			return broken("truncated manifest")
		}
		entries = append(entries, e)
	}
	// phar.require_hash is on by default, so phar refuses an unsigned archive.
	if flags&pharSignatureFlag == 0 {
		return fmt.Errorf("phar \"%s\" does not have a signature", file)
	}
	contentEnd, err := verifyPharSignature(file, data)
	if err != nil {
		return err
	}
	pos := manifestEnd
	for _, e := range entries {
		if pos+int(e.compressed) > contentEnd {
			return broken("truncated entry " + e.name)
		}
		raw := data[pos : pos+int(e.compressed)]
		pos += int(e.compressed)
		if isPharInternal(e.name) || strings.HasSuffix(e.name, "/") {
			continue
		}
		content, err := pharContent(raw, e, t.limits.MaxBytes)
		if err != nil {
			return broken(fmt.Sprintf("%s: %v", e.name, err))
		}
		if crc32.ChecksumIEEE(content) != e.crc {
			return broken("crc32 mismatch on file \"" + e.name + "\"")
		}
		if err := t.file(e.name, fs.FileMode(e.flags&pharPermMask), bytes.NewReader(content)); err != nil {
			return err
		}
	}
	return nil
}

func pharContent(raw []byte, e pharEntry, limit int64) ([]byte, error) {
	var stream io.Reader
	switch {
	case e.flags&pharEntryGzip != 0:
		stream = flate.NewReader(bytes.NewReader(raw))
	case e.flags&pharEntryBzip2 != 0:
		stream = bzip2.NewReader(bytes.NewReader(raw))
	default:
		stream = bytes.NewReader(raw)
	}
	if int64(e.size) > limit {
		return nil, ErrLimit
	}
	content, err := io.ReadAll(io.LimitReader(stream, int64(e.size)+1))
	if err != nil {
		return nil, err
	}
	if len(content) != int(e.size) {
		return nil, errors.New("size mismatch")
	}
	return content, nil
}

// verifyPharSignature checks the trailing "<hash><type>GBMB" and returns where the content ends.
func verifyPharSignature(file string, data []byte) (int, error) {
	broken := fmt.Errorf("phar \"%s\" has a broken signature", file)
	if len(data) < 8 || !bytes.HasSuffix(data, []byte("GBMB")) {
		return 0, broken
	}
	kind := binary.LittleEndian.Uint32(data[len(data)-8:])
	algorithm, ok := pharSignatures[kind]
	if !ok {
		return 0, fmt.Errorf("phar \"%s\" uses a signature type Pico cannot verify (0x%x)", file, kind)
	}
	h := algorithm.new()
	end := len(data) - 8 - h.Size()
	if end < 0 {
		return 0, broken
	}
	h.Write(data[:end])
	if !bytes.Equal(h.Sum(nil), data[end:len(data)-8]) {
		return 0, fmt.Errorf("phar \"%s\" %s signature could not be verified: broken signature", file, algorithm.name)
	}
	return end, nil
}

type pharReader struct {
	data []byte
	pos  int
	err  error
}

func (r *pharReader) bytes(n int) []byte {
	if r.err != nil || n < 0 || r.pos+n > len(r.data) {
		r.err = io.ErrUnexpectedEOF
		return nil
	}
	b := r.data[r.pos : r.pos+n]
	r.pos += n
	return b
}

func (r *pharReader) skip(n int) { r.bytes(n) }

func (r *pharReader) u32() uint32 {
	b := r.bytes(4)
	if b == nil {
		return 0
	}
	return binary.LittleEndian.Uint32(b)
}
