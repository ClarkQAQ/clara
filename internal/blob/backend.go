package blob

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"clara-cloud/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
)

type backend interface {
	put(context.Context, string, []byte) error
	read(context.Context, string, int64) ([]byte, error)
	remove(context.Context, string) error
}

type local struct{ root string }

func (l local) name(key string) string { return filepath.Join(l.root, key[:2], key[2:]) }

func (l local) put(ctx context.Context, key string, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := l.name(key)
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(name), ".upload-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(body)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), name); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(name))
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

func (l local) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.Open(l.name(key))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, limit))
}

func (l local) remove(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := os.Remove(l.name(key))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

type objectStore struct {
	client *s3.Client
	bucket string
	prefix string
}

func (s objectStore) put(ctx context.Context, key string, body []byte) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(s.prefix + key),
		Body: bytes.NewReader(body), ContentLength: aws.Int64(int64(len(body))),
	})
	return err
}

func (s objectStore) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	result, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.prefix + key)})
	if err != nil {
		var failure smithy.APIError
		if errors.As(err, &failure) && (failure.ErrorCode() == "NoSuchKey" || failure.ErrorCode() == "NotFound") {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	defer result.Body.Close()
	return io.ReadAll(io.LimitReader(result.Body, limit))
}

func (s objectStore) remove(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.prefix + key)})
	return err
}

func openBackend(ctx context.Context, cfg config.Env) (backend, error) {
	switch cfg.BlobBackend {
	case "localfs":
		return local{root: filepath.Join(cfg.DataRoot, "blobs")}, nil
	case "s3fs":
		if cfg.S3Bucket == "" {
			return nil, fmt.Errorf("S3_BUCKET is required")
		}
		credentials, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.S3Region))
		if err != nil {
			return nil, err
		}
		client := s3.NewFromConfig(credentials, func(options *s3.Options) {
			if cfg.S3Endpoint != "" {
				options.BaseEndpoint = aws.String(cfg.S3Endpoint)
				options.UsePathStyle = true
			}
		})
		prefix := strings.Trim(cfg.S3Prefix, "/")
		if prefix != "" {
			prefix += "/"
		}
		return objectStore{client: client, bucket: cfg.S3Bucket, prefix: prefix}, nil
	default:
		return nil, fmt.Errorf("unknown Blob backend %q", cfg.BlobBackend)
	}
}
