package sftp

import (
	"context"
	"io"
	"time"

	"clara/pkg/util/transferidle"
	"github.com/pkg/sftp"
)

// One Cloud file operation owns the SSH session. Closing that session also
// interrupts blocked SFTP reads through jump hosts that lack socket deadlines.
type transferFile struct {
	ctx       context.Context
	file      *sftp.File
	idle      time.Duration
	interrupt func()
}

func (s *FS) transfer(ctx context.Context, file *sftp.File) *transferFile {
	return &transferFile{ctx, file, transferidle.Timeout(ctx, s.idle), func() { _ = s.Close() }}
}
func (f *transferFile) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return transferidle.During(f.ctx, f.idle, f.interrupt, func() (int, error) { return f.file.Read(p) })
}
func (f *transferFile) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return transferidle.During(f.ctx, f.idle, f.interrupt, func() (int, error) { return f.file.Write(p) })
}
func (f *transferFile) Seek(offset int64, whence int) (int64, error) {
	return f.file.Seek(offset, whence)
}
func (f *transferFile) Close() error { return f.file.Close() }

func (f *transferFile) copy(src io.Reader) error {
	// Keep progress visible even when src implements WriterTo in a single write.
	_, err := io.Copy(f, struct{ io.Reader }{src})
	return err
}
