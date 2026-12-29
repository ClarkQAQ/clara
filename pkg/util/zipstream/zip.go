// Package zipstream reads and writes one ZIP directory entry at a time.
// It delegates compression, CRC checks, local headers and ZIP64 extras to archive/zip.
package zipstream

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"os"
)

const (
	end     = 0x06054b50
	end64   = 0x06064b50
	locator = 0x07064b50
	central = 0x02014b50
)

var le = binary.LittleEndian

type directory struct{ offset, size, count int64 }

func (d directory) footer() []byte {
	var b []byte
	if d.count >= math.MaxUint16 || d.offset >= math.MaxUint32 || d.size >= math.MaxUint32 {
		b = make([]byte, 76)
		le.PutUint32(b, end64)
		le.PutUint64(b[4:], 44)
		le.PutUint16(b[12:], 45)
		le.PutUint16(b[14:], 45)
		le.PutUint64(b[24:], uint64(d.count))
		le.PutUint64(b[32:], uint64(d.count))
		le.PutUint64(b[40:], uint64(d.size))
		le.PutUint64(b[48:], uint64(d.offset))
		le.PutUint32(b[56:], locator)
		le.PutUint64(b[64:], uint64(d.offset+d.size))
		le.PutUint32(b[72:], 1)
	}
	var f [22]byte
	le.PutUint32(f[:], end)
	le.PutUint16(f[8:], uint16(min(d.count, math.MaxUint16)))
	le.PutUint16(f[10:], uint16(min(d.count, math.MaxUint16)))
	le.PutUint32(f[12:], uint32(min(d.size, math.MaxUint32)))
	le.PutUint32(f[16:], uint32(min(d.offset, math.MaxUint32)))
	return append(b, f[:]...)
}

func readDirectory(r io.ReaderAt, size int64, comment bool) (directory, error) {
	var d directory
	if size < 22 {
		return d, zip.ErrFormat
	}
	n := int64(22)
	if comment {
		n = min(size, 22+math.MaxUint16)
	}
	b := make([]byte, n)
	if _, err := r.ReadAt(b, size-n); err != nil {
		return d, err
	}
	i := len(b) - 22
	for i >= 0 && (le.Uint32(b[i:]) != end || i+22+int(le.Uint16(b[i+20:])) != len(b)) {
		i--
	}
	if i < 0 {
		return d, zip.ErrFormat
	}
	f := b[i:]
	d = directory{int64(le.Uint32(f[16:])), int64(le.Uint32(f[12:])), int64(le.Uint16(f[10:]))}
	pos := size - n + int64(i)
	if d.count == math.MaxUint16 || d.offset == math.MaxUint32 || d.size == math.MaxUint32 {
		var l [20]byte
		if pos >= 20 {
			if _, err := r.ReadAt(l[:], pos-20); err != nil {
				return d, err
			}
			if le.Uint32(l[:]) == locator {
				var hdr [56]byte
				pos = int64(le.Uint64(l[8:]))
				if pos < 0 || pos > size-76 {
					return d, zip.ErrFormat
				}
				if _, err := r.ReadAt(hdr[:], pos); err != nil {
					return d, err
				}
				if le.Uint32(hdr[:]) != end64 {
					return d, zip.ErrFormat
				}
				d = directory{int64(le.Uint64(hdr[48:])), int64(le.Uint64(hdr[40:])), int64(le.Uint64(hdr[32:]))}
			}
		}
	}
	if d.count < 0 || d.offset < 0 || d.size < 0 || d.offset > pos-d.size || d.count > d.size/46 {
		return d, zip.ErrFormat
	}
	return d, nil
}

// Writer spools completed central records separately from the compressed data.
// Both files belong to the caller. Close finishes the archive without closing them.
type Writer struct {
	out, index *os.File
	d          directory
}

func NewWriter(out, index *os.File) *Writer { return &Writer{out: out, index: index} }
func (w *Writer) Size() int64               { return w.d.offset + w.d.size + int64(len(w.d.footer())) }
func (w *Writer) Add(h zip.FileHeader, src io.Reader) error {
	z := zip.NewWriter(w.out)
	z.SetOffset(w.d.offset)
	dst, err := z.CreateHeader(&h)
	if err != nil {
		return err
	}
	if src != nil {
		if _, err = io.Copy(dst, src); err != nil {
			return err
		}
	}
	if err = z.Close(); err != nil {
		return err
	}
	size, err := w.out.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	d, err := readDirectory(w.out, size, false)
	if err != nil {
		return err
	}
	if _, err = io.CopyN(w.index, io.NewSectionReader(w.out, d.offset, d.size), d.size); err != nil {
		return err
	}
	w.d.offset = d.offset
	w.d.size += d.size
	w.d.count++
	_, err = w.out.Seek(d.offset, io.SeekStart)
	return err
}
func (w *Writer) Close() error {
	if _, err := io.CopyN(w.out, io.NewSectionReader(w.index, 0, w.d.size), w.d.size); err != nil {
		return err
	}
	if _, err := w.out.Write(w.d.footer()); err != nil {
		return err
	}
	return w.out.Truncate(w.Size())
}

// Expose one central record and a matching end record, preserving the original
// offsets of all local file data for zip.File.Open.
type single struct {
	io.ReaderAt
	offset int64
	tail   []byte
}

func (s single) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, zip.ErrFormat
	}
	n := 0
	if off < s.offset {
		k := min(int64(len(p)), s.offset-off)
		var err error
		n, err = s.ReaderAt.ReadAt(p[:k], off)
		if err != nil || n == len(p) {
			return n, err
		}
		off += int64(n)
	}
	m, err := bytes.NewReader(s.tail).ReadAt(p[n:], off-s.offset)
	return n + m, err
}

func Walk(ctx context.Context, r io.ReaderAt, size int64, visit func(*zip.File) error) error {
	d, err := readDirectory(r, size, true)
	if err != nil {
		return err
	}
	entries := io.NewSectionReader(r, d.offset, d.size)
	for range d.count {
		if err := ctx.Err(); err != nil {
			return err
		}
		var h [46]byte
		if _, err = io.ReadFull(entries, h[:]); err != nil {
			return err
		}
		if le.Uint32(h[:]) != central {
			return zip.ErrFormat
		}
		n := 46 + int(le.Uint16(h[28:])) + int(le.Uint16(h[30:])) + int(le.Uint16(h[32:]))
		record := make([]byte, n, n+98)
		copy(record, h[:])
		if _, err = io.ReadFull(entries, record[46:]); err != nil {
			return err
		}
		tail := append(record, directory{d.offset, int64(n), 1}.footer()...)
		z, err := zip.NewReader(single{r, d.offset, tail}, d.offset+int64(len(tail)))
		if err != nil {
			return err
		}
		if len(z.File) != 1 {
			return zip.ErrFormat
		}
		if err = visit(z.File[0]); err != nil {
			return err
		}
	}
	if left, err := entries.Seek(0, io.SeekCurrent); err != nil || left != d.size {
		return zip.ErrFormat
	}
	return nil
}
