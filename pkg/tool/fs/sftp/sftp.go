// Package sftp provides an SFTP-backed Clara Core filesystem.
package sftp

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	clarafs "clara/pkg/tool/fs"
	"clara/pkg/tool/internal/sshclient"
	"clara/pkg/util/errs"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// ErrSSHHandshake identifies a failure before the SFTP subsystem starts.
var ErrSSHHandshake = sshclient.ErrHandshake

// Config describes one SSH/SFTP connection.
type Config struct {
	Address              string
	User                 string
	Password             string
	PrivateKey           []byte
	HostKeyCallback      ssh.HostKeyCallback
	AllowInsecureHostKey bool
	Root                 string
	Timeout              time.Duration
	// DialContext opens the transport for the configured address. Nil dials TCP directly.
	// The filesystem closes the returned connection.
	DialContext func(context.Context, string, string) (net.Conn, error)
}

// FS maps logical paths below a remote SFTP root.
type FS struct {
	ssh       *ssh.Client
	client    *sftp.Client
	root      string
	closeOnce sync.Once
	closeErr  error
}

// Dial opens an SFTP filesystem.
func Dial(ctx context.Context, config Config) (*FS, error) {
	if strings.TrimSpace(config.Address) == "" || !strings.Contains(config.Address, ":") {
		return nil, errs.New(errs.CodeInvalidArgument, "SFTP address must include a host and port")
	}
	if config.User == "" {
		return nil, errs.New(errs.CodeInvalidArgument, "SFTP user is required")
	}
	if config.HostKeyCallback == nil {
		if !config.AllowInsecureHostKey {
			return nil, errs.New(errs.CodeForbidden, "SFTP host-key callback is required")
		}
		config.HostKeyCallback = ssh.InsecureIgnoreHostKey()
	}
	auth, err := authMethods(config)
	if err != nil {
		return nil, err
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	sshConfig := &ssh.ClientConfig{
		User: config.User, Auth: auth, HostKeyCallback: config.HostKeyCallback, Timeout: timeout,
	}
	return sshclient.Open(ctx, config.Address, config.DialContext, sshConfig, func(client *ssh.Client) (*FS, error) {
		return openFS(client, config.Root)
	})
}

func openFS(sshClient *ssh.Client, root string) (*FS, error) {
	client, err := sftp.NewClient(sshClient)
	if err != nil {
		return nil, err
	}
	root = strings.TrimSpace(root)
	if root == "" {
		root = "."
	}
	resolved, err := client.RealPath(root)
	if err != nil {
		_ = sshClient.Close()
		_ = client.Close()
		return nil, err
	}
	return &FS{ssh: sshClient, client: client, root: path.Clean(resolved)}, nil
}

func authMethods(config Config) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if len(config.PrivateKey) > 0 {
		signer, err := ssh.ParsePrivateKey(config.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if config.Password != "" {
		methods = append(methods, ssh.Password(config.Password))
	}
	if len(methods) == 0 {
		return nil, errs.New(errs.CodeUnauthorized, "SFTP requires a password or private key")
	}
	return methods, nil
}

// Close closes the SFTP and SSH clients.
func (s *FS) Close() error {
	s.closeOnce.Do(func() {
		sshErr := s.ssh.Close()
		clientErr := s.client.Close()
		if errors.Is(clientErr, io.EOF) || errors.Is(clientErr, net.ErrClosed) {
			clientErr = nil
		}
		s.closeErr = errors.Join(sshErr, clientErr)
	})
	return s.closeErr
}

// ResolveDir maps a logical directory to its remote command path.
func (s *FS) ResolveDir(ctx context.Context, value clarafs.Path) (string, error) {
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return "", err
	}
	info, err := s.client.Stat(target)
	if err != nil {
		return "", mapError(err)
	}
	if !info.IsDir() {
		return "", errs.New(errs.CodeInvalidArgument, "working directory is not a directory")
	}
	return target, nil
}

func (s *FS) remote(ctx context.Context, value clarafs.Path, allowFinalLink bool) (string, error) {
	clean, err := clarafs.Clean(value.String())
	if err != nil {
		return "", err
	}
	relative := strings.TrimPrefix(clean.String(), "/")
	if relative == "" {
		return s.root, ctx.Err()
	}
	parts := strings.Split(relative, "/")
	target := s.root
	for i, part := range parts {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		target = path.Join(target, part)
		info, err := s.client.Lstat(target)
		if errs.IsCode(mapError(err), errs.CodeNotFound) {
			return path.Join(target, strings.Join(parts[i+1:], "/")), nil
		}
		if err != nil {
			return "", mapError(err)
		}
		if info.Mode()&os.ModeSymlink != 0 && (!allowFinalLink || i != len(parts)-1) {
			return "", errs.ErrForbidden
		}
	}
	return target, nil
}

func (s *FS) Stat(ctx context.Context, value clarafs.Path) (clarafs.Entry, error) {
	if err := ctx.Err(); err != nil {
		return clarafs.Entry{}, err
	}
	target, err := s.remote(ctx, value, true)
	if err != nil {
		return clarafs.Entry{}, err
	}
	info, err := s.client.Lstat(target)
	if err != nil {
		return clarafs.Entry{}, mapError(err)
	}
	clean, _ := clarafs.Clean(value.String())
	return clarafs.Entry{
		Path: clean, Name: clean.Base(), Size: info.Size(), Mode: info.Mode(),
		ModTime: info.ModTime(), IsDir: info.IsDir(), IsLink: info.Mode()&os.ModeSymlink != 0,
	}, nil
}

func (s *FS) ReadDir(ctx context.Context, value clarafs.Path) ([]clarafs.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return nil, err
	}
	items, err := s.client.ReadDirContext(ctx, target)
	if err != nil {
		return nil, mapError(err)
	}
	out := make([]clarafs.Entry, 0, len(items))
	for _, info := range items {
		child, err := clarafs.Join(value, info.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, clarafs.Entry{
			Path: child, Name: info.Name(), Size: info.Size(), Mode: info.Mode(),
			ModTime: info.ModTime(), IsDir: info.IsDir(), IsLink: info.Mode()&os.ModeSymlink != 0,
		})
	}
	return out, nil
}

func (s *FS) Open(ctx context.Context, value clarafs.Path) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return nil, err
	}
	file, err := s.client.Open(target)
	if err != nil {
		return nil, mapError(err)
	}
	return file, nil
}

func (s *FS) ReadFile(ctx context.Context, value clarafs.Path, max int64) ([]byte, error) {
	return clarafs.ReadStream(ctx, s, value, max)
}

func (s *FS) ReadAt(ctx context.Context, value clarafs.Path, offset, limit int64) ([]byte, error) {
	if offset < 0 || limit < 0 {
		return nil, errs.New(errs.CodeInvalidArgument, "negative read range")
	}
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return nil, err
	}
	file, err := s.client.Open(target)
	if err != nil {
		return nil, mapError(err)
	}
	defer file.Close()
	return io.ReadAll(io.NewSectionReader(file, offset, limit))
}

func (s *FS) WriteFile(ctx context.Context, value clarafs.Path, data []byte, options clarafs.WriteOptions) (clarafs.Entry, error) {
	return s.WriteStream(ctx, value, bytes.NewReader(data), options)
}

func (s *FS) WriteStream(ctx context.Context, value clarafs.Path, reader io.Reader, options clarafs.WriteOptions) (clarafs.Entry, error) {
	if err := ctx.Err(); err != nil {
		return clarafs.Entry{}, err
	}
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return clarafs.Entry{}, err
	}
	if !options.Overwrite {
		if _, err := s.client.Lstat(target); !errs.IsCode(mapError(err), errs.CodeNotFound) {
			if err == nil {
				err = errs.ErrConflict
			}
			return clarafs.Entry{}, mapError(err)
		}
	}
	if options.CreateDirs {
		if err := s.client.MkdirAll(path.Dir(target)); err != nil {
			return clarafs.Entry{}, mapError(err)
		}
	}
	temp := path.Join(path.Dir(target), ".clara-core-write-"+rand.Text())
	file, err := s.client.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return clarafs.Entry{}, mapError(err)
	}
	_, writeErr := io.Copy(file, reader)
	mode := options.Mode
	if mode == 0 {
		mode = 0o644
	}
	if writeErr == nil {
		writeErr = file.Chmod(mode)
	}
	if err := errors.Join(writeErr, file.Close(), ctx.Err()); err != nil {
		return clarafs.Entry{}, errors.Join(err, s.client.Remove(temp))
	}
	if options.Overwrite {
		if _, ok := s.client.HasExtension("posix-rename@openssh.com"); ok {
			err = s.client.PosixRename(temp, target)
		} else {
			err = s.client.Rename(temp, target)
		}
	} else {
		err = s.client.Rename(temp, target)
	}
	if err != nil {
		return clarafs.Entry{}, errors.Join(mapError(err), s.client.Remove(temp))
	}
	return s.Stat(ctx, value)
}

func (s *FS) MkdirAll(ctx context.Context, value clarafs.Path, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return err
	}
	return s.client.MkdirAll(target)
}

func (s *FS) Remove(ctx context.Context, value clarafs.Path, options clarafs.RemoveOptions) error {
	if err := clarafs.EnsureNotRoot(value); err != nil {
		return err
	}
	target, err := s.remote(ctx, value, true)
	if err != nil {
		return err
	}
	info, err := s.client.Lstat(target)
	if err != nil {
		return mapError(err)
	}
	if !info.IsDir() {
		return mapError(s.client.Remove(target))
	}
	if !options.Recursive {
		return mapError(s.client.RemoveDirectory(target))
	}
	return s.removeTree(ctx, target)
}

func (s *FS) removeTree(ctx context.Context, directory string) error {
	children, err := s.client.ReadDirContext(ctx, directory)
	if err != nil {
		return mapError(err)
	}
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := path.Join(directory, child.Name())
		if child.IsDir() {
			err = s.removeTree(ctx, name)
		} else {
			err = s.client.Remove(name)
		}
		if err != nil {
			return mapError(err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return mapError(s.client.RemoveDirectory(directory))
}

func (s *FS) Rename(ctx context.Context, from, to clarafs.Path) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := errors.Join(clarafs.EnsureNotRoot(from), clarafs.EnsureNotRoot(to)); err != nil {
		return err
	}
	source, err := s.remote(ctx, from, true)
	if err != nil {
		return err
	}
	target, err := s.remote(ctx, to, false)
	if err != nil {
		return err
	}
	if err := s.client.MkdirAll(path.Dir(target)); err != nil {
		return err
	}
	return mapError(s.client.Rename(source, target))
}

func mapError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, sftp.ErrSSHFxConnectionLost) || errors.Is(err, sftp.ErrSSHFxNoConnection) {
		return errors.Join(clarafs.ErrOutcomeUnknown, err)
	}
	if errors.Is(err, os.ErrExist) {
		return errs.Wrap(errs.CodeConflict, "remote path already exists", err)
	}
	if errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not exist") {
		return errs.Wrap(errs.CodeNotFound, "remote path not found", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "permission") {
		return errs.Wrap(errs.CodeForbidden, "remote permission denied", err)
	}
	return err
}

var _ clarafs.FS = (*FS)(nil)

func (s *FS) Mkdir(ctx context.Context, value clarafs.Path, mode fs.FileMode) error {
	target, err := s.remote(ctx, value, false)
	if err != nil {
		return err
	}
	if err := s.client.Mkdir(target); err != nil {
		if _, statErr := s.client.Lstat(target); statErr == nil {
			return errs.Wrap(errs.CodeConflict, "remote path already exists", err)
		}
		return mapError(err)
	}
	return nil
}

func (s *FS) RenameNoReplace(ctx context.Context, from, to clarafs.Path) error {
	// Some servers implement v3 RENAME as a POSIX rename. Recheck just
	// before publication, and avoid the explicit overwrite extension.
	if _, err := s.Stat(ctx, to); err == nil {
		return errs.ErrConflict
	} else if !errs.IsCode(err, errs.CodeNotFound) {
		return err
	}
	if err := s.Rename(ctx, from, to); err != nil {
		if _, statErr := s.Stat(ctx, to); statErr == nil {
			return errs.Wrap(errs.CodeConflict, "remote destination already exists", err)
		}
		return err
	}
	return nil
}
