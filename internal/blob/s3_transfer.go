package blob

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// TransferOrigins returns the external origins used by browser-side transfers.
func (s *Store) TransferOrigins() []string {
	store, ok := s.backend.(objectStore)
	if !ok {
		return nil
	}
	redirect := s.config.S3DownloadMode == "redirect"
	var origins []string
	if s.config.S3UploadMode == "presigned" || (redirect && (store.cdnEndpoint == nil || !s.config.S3CDNSigned)) {
		origins = append(origins, store.publicEndpoint.Scheme+"://"+s3RequestHost(store.publicEndpoint))
	}
	if redirect && store.cdnEndpoint != nil {
		origin := store.cdnEndpoint.Scheme + "://" + s3RequestHost(*store.cdnEndpoint)
		if !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	return origins
}

func (s objectStore) presign(method, key string, headers http.Header, query url.Values, expiry time.Duration, now time.Time) (string, error) {
	return s.presignAtEndpoint(s.publicEndpoint, "", method, key, headers, query, expiry, now)
}

func (s objectStore) presignDownload(key string, query url.Values, expiry time.Duration, now time.Time, useCDN bool) (string, error) {
	if useCDN && s.cdnEndpoint != nil {
		return s.presignAtEndpoint(*s.cdnEndpoint, s.cdnSigningHost, http.MethodGet, key, nil, query, expiry, now)
	}
	return s.presign(http.MethodGet, key, nil, query, expiry, now)
}

func (s objectStore) presignAtEndpoint(endpoint url.URL, host, method, key string, headers http.Header, query url.Values, expiry time.Duration, now time.Time) (string, error) {
	address, err := s3BrowserURL(endpoint, key)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(method, address.String(), nil)
	if err != nil {
		return "", err
	}
	if host == "" {
		host = s3RequestHost(address)
	}
	req.Host = host
	if headers != nil {
		req.Header = headers.Clone()
	}
	return presignS3Request(req, query, expiry, s.credentials, s.region, now)
}

func (s objectStore) cdnURL(key string) (string, error) {
	if s.cdnEndpoint == nil {
		return "", errors.New("S3_CDN_URL is required")
	}
	target, err := s3BrowserURL(*s.cdnEndpoint, key)
	if err != nil {
		return "", err
	}
	return target.String(), nil
}

func s3BrowserURL(endpoint url.URL, key string) (url.URL, error) {
	target := s3ObjectURL(endpoint, key)
	for segment := range strings.SplitSeq(target.Path, "/") {
		if segment == "." || segment == ".." {
			return url.URL{}, errors.New("S3 browser URL contains a dot path segment")
		}
	}
	return target, nil
}

func (s objectStore) copyObject(ctx context.Context, key, sourceKey, etag, contentType string) error {
	headers := make(http.Header)
	headers.Set("Content-Type", contentType)
	return s.copyAtEndpoint(ctx, s.endpoint, key, sourceKey, etag, headers)
}

func (s objectStore) copyAcrossBuckets(ctx context.Context, bucket, key, sourceKey, etag string, headers http.Header) error {
	endpoint, err := s3Endpoint(s.address, s.region, bucket)
	if err != nil {
		return err
	}
	return s.copyAtEndpoint(ctx, endpoint, key, sourceKey, etag, headers)
}

func (s objectStore) copyAtEndpoint(ctx context.Context, endpoint url.URL, key, sourceKey, etag string, headers http.Header) error {
	if etag == "" {
		return errors.New("S3 copy requires a source ETag")
	}
	if headers == nil {
		headers = make(http.Header)
	} else {
		headers = headers.Clone()
	}
	if headers.Get("Content-Type") == "" {
		headers.Set("Content-Type", "application/octet-stream")
	}
	headers.Set("X-Amz-Copy-Source", "/"+escapeS3Path(s.bucket, false)+"/"+escapeS3Path(sourceKey, true))
	headers.Set("X-Amz-Copy-Source-If-Match", etag)
	headers.Set("X-Amz-Metadata-Directive", "REPLACE")
	resp, err := s.request(ctx, endpoint, http.MethodPut, key, headers, s3Payload{})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	const maxCopyResponse = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCopyResponse+1))
	if err != nil {
		return err
	}
	if len(body) > maxCopyResponse {
		return errors.New("S3 copy response is too large")
	}
	var result struct {
		XMLName xml.Name
		Code    string
		Message string
		ETag    string
	}
	if err := xml.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("decode S3 copy response: %w", err)
	}
	if result.XMLName.Local == "Error" {
		return fmt.Errorf("S3 copy: %w", &s3ResponseError{
			status: resp.StatusCode, code: result.Code, message: result.Message, requestID: resp.Header.Get("X-Amz-Request-Id"),
		})
	}
	if result.XMLName.Local != "CopyObjectResult" || result.ETag == "" {
		return errors.New("S3 copy returned an invalid result")
	}
	return nil
}
