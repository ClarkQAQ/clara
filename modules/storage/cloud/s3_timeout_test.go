package blob

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"clara/pkg/util/transferidle"
)

type s3RoundTrip func(*http.Request) (*http.Response, error)

func (f s3RoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestS3IdleTracksEachByteOnce(t *testing.T) {
	store := openS3TestBackend(t, s3TestConfig("https://s3.test")).(objectStore)
	synctest.Test(t, func(t *testing.T) {
		ctx := transferidle.WithTimeout(t.Context(), 3*time.Second)
		attempts := 0
		store.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
			attempts++
			time.Sleep(time.Second)
			if _, err := io.ReadFull(req.Body, make([]byte, 2)); err != nil {
				t.Fatal(err)
			}
			if attempts == 1 {
				return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
			}
			<-req.Context().Done()
			return nil, context.Cause(req.Context())
		})
		started := time.Now()
		err := store.put(ctx, "file", []byte("abcdef"))
		if !errors.Is(err, context.DeadlineExceeded) || attempts != 2 || time.Since(started) != 4*time.Second {
			t.Fatalf("retry reset the idle clock: %d attempts, %v after %v", attempts, err, time.Since(started))
		}
	})
}

func TestS3IdleTransferContinuesWhileMoving(t *testing.T) {
	store := openS3TestBackend(t, s3TestConfig("https://s3.test")).(objectStore)
	synctest.Test(t, func(t *testing.T) {
		ctx := transferidle.WithTimeout(t.Context(), 20*time.Second)
		var puts, gets int
		const data = "abcdefghijklmnop"
		store.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPut {
				puts++
				var received strings.Builder
				for range len(data) {
					time.Sleep(15 * time.Second)
					if _, err := io.CopyN(&received, req.Body, 1); err != nil || req.Context().Err() != nil {
						t.Fatal("active PUT canceled", err)
					}
				}
				if received.String() != data {
					t.Fatal("corrupted object")
				}
				return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
			}
			gets++
			reader, writer := io.Pipe()
			go func() {
				defer writer.Close()
				for _, v := range data {
					time.Sleep(15 * time.Second)
					if req.Context().Err() != nil {
						return
					}
					if _, err := io.WriteString(writer, string(v)); err != nil {
						return
					}
				}
			}()
			return &http.Response{StatusCode: 200, Body: reader}, nil
		})
		if err := store.put(ctx, "file", []byte(data)); err != nil {
			t.Fatal(err)
		}
		got, err := store.read(ctx, "file", 100)
		if err != nil || string(got) != data || puts != 1 || gets != 1 {
			t.Fatalf("GET=%d PUT=%d body=%q err=%v", gets, puts, got, err)
		}
	})
}

func TestS3UploadWaitsForCommit(t *testing.T) {
	store := openS3TestBackend(t, s3TestConfig("https://s3.test")).(objectStore)
	synctest.Test(t, func(t *testing.T) {
		ctx := transferidle.WithUploadTimeout(t.Context(), 2*time.Minute)
		attempts := 0
		store.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
			attempts++
			time.Sleep(90 * time.Second)
			if req.Context().Err() != nil {
				t.Fatal("ordinary HTTP timeout stopped a PUT")
			}
			if _, err := io.Copy(io.Discard, req.Body); err != nil {
				t.Fatal(err)
			}
			trace := httptrace.ContextClientTrace(req.Context())
			trace.WroteRequest(httptrace.WroteRequestInfo{})
			time.Sleep(3 * time.Minute)
			if req.Context().Err() != nil {
				t.Fatal("idle limit interrupted object verification")
			}
			return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
		})
		if err := store.put(ctx, "upload", []byte("data")); err != nil || attempts != 1 {
			t.Fatal(err, attempts)
		}
		store.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, context.Cause(req.Context())
		})
		start := time.Now()
		if _, err := store.read(ctx, "download", 10); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != time.Minute {
			t.Fatal("read inherited upload budget", time.Since(start), err)
		}
	})
}

func TestS3UploadProgressOutlivesSignature(t *testing.T) {
	cfg := s3TestConfig("https://s3.test")
	cfg.S3UploadMode = "presigned"
	store := openS3TransferStore(t, cfg)
	defer store.Close()
	remote := store.backend.(objectStore)
	gets := 0
	remote.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet {
			t.Fatalf("unexpected request %s", req.Method)
		}
		gets++
		return &http.Response{StatusCode: 200, ContentLength: 80, Header: http.Header{"Etag": {`"fixture"`}}, Body: io.NopCloser(strings.NewReader(strings.Repeat("a", 80)))}, nil
	})
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		grant, err := store.BeginUpload(ctx, "one", "/long", 80)
		if err != nil {
			t.Fatal(err)
		}
		for i := int64(1); i <= 80; i++ {
			time.Sleep(15 * time.Second)
			if err := store.ReportUploadProgress(ctx, "one", grant.ID, i); err != nil {
				t.Fatal(err)
			}
		}
		effective, err := store.uploadRow(ctx, "one", grant.ID)
		if err != nil || effective.ExpiresAt != grant.ExpiresAt.UnixMilli() || !time.Now().After(grant.ExpiresAt.Add(10*time.Minute)) {
			t.Fatal("signature was extended or original confirmation cutoff was not crossed", err)
		}
		time.Sleep(time.Second)
		if err := store.ReportUploadProgress(ctx, "one", grant.ID, 80); err != nil {
			t.Fatal(err)
		}
		unchanged, err := store.uploadRow(ctx, "one", grant.ID)
		if err != nil || unchanged.CleanupAt != effective.CleanupAt {
			t.Fatal("duplicate progress kept an upload alive")
		}
		if err := store.RenewUpload(ctx, "one", grant.ID); err != nil {
			t.Fatal(err)
		}
		renewed, err := store.uploadRow(ctx, "one", grant.ID)
		if err != nil || renewed.ProgressBytes != effective.ProgressBytes || renewed.CleanupAt <= effective.CleanupAt || renewed.ExpiresAt != effective.ExpiresAt {
			t.Fatal("legacy heartbeat changed progress or failed to renew", err)
		}
		session, reader, err := store.OpenUpload(ctx, "one", grant.ID)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil || len(body) != 80 || session.Progress != 80 || gets != 1 {
			t.Fatal("could not verify uploaded bytes", err)
		}
		time.Sleep(3 * store.Limits().HTTPTimeout)
		if _, err := store.UploadStatus(ctx, "one", grant.ID); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("inactive session never expired: %v", err)
		}
	})
}

func TestS3ToolKeepsExecutionDeadline(t *testing.T) {
	store := openS3TestBackend(t, s3TestConfig("https://s3.test")).(objectStore)
	synctest.Test(t, func(t *testing.T) {
		base := transferidle.WithTimeout(t.Context(), time.Minute)
		for _, wait := range []time.Duration{10 * time.Minute, time.Minute} {
			ctx, cancel := context.WithTimeout(transferidle.WithOwner(base), wait)
			calls := 0
			store.client.Transport = s3RoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if data, err := io.ReadAll(req.Body); err != nil || string(data) != "audio" {
					t.Fatalf("PUT body %q: %v", data, err)
				}
				select {
				case <-req.Context().Done():
					return nil, req.Context().Err()
				case <-time.After(90 * time.Second):
					return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
				}
			})
			start := time.Now()
			err := store.put(ctx, "voice.wav", []byte("audio"))
			cancel()
			if calls != 1 || time.Since(start) != min(wait, 90*time.Second) || (wait == time.Minute && !errors.Is(err, context.DeadlineExceeded)) || (wait > time.Minute && err != nil) {
				t.Fatalf("wait %v: calls=%d elapsed=%v err=%v", wait, calls, time.Since(start), err)
			}
		}
	})
}
