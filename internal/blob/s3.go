package blob

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"clara-cloud/internal/config"
)

type objectStore struct {
	client      *http.Client
	endpoint    url.URL
	prefix      string
	region      string
	credentials s3Credentials
}

func openS3Backend(cfg config.Env) (backend, error) {
	for _, setting := range []struct{ name, value string }{
		{"S3_BUCKET", cfg.S3Bucket},
		{"S3_ACCESS_KEY_ID", cfg.S3AccessKeyID},
		{"S3_SECRET_ACCESS_KEY", cfg.S3SecretAccessKey},
	} {
		if strings.TrimSpace(setting.value) == "" {
			return nil, fmt.Errorf("%s is required", setting.name)
		}
	}
	region := cfg.S3Region
	if region == "" || strings.ContainsAny(region, "/ \r\n\t") {
		return nil, errors.New("S3_REGION must be a valid signing region")
	}
	endpoint, err := s3Endpoint(cfg.S3Endpoint, region, cfg.S3Bucket)
	if err != nil {
		return nil, err
	}
	prefix := strings.Trim(cfg.S3Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	return objectStore{
		client: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		endpoint: endpoint,
		prefix:   prefix,
		region:   region,
		credentials: s3Credentials{
			accessKeyID:     cfg.S3AccessKeyID,
			secretAccessKey: cfg.S3SecretAccessKey,
			sessionToken:    cfg.S3SessionToken,
		},
	}, nil
}

func s3Endpoint(address, region, bucket string) (url.URL, error) {
	var endpoint url.URL
	pathStyle := true
	if address == "" {
		if !isS3DNSLabel(region) {
			return url.URL{}, errors.New("S3_REGION must be a DNS label when S3_ENDPOINT is empty")
		}
		endpoint.Scheme = "https"
		endpoint.Host = "s3." + region + "." + s3DNSSuffix(region)
		if isS3DNSLabel(bucket) {
			endpoint.Host = bucket + "." + endpoint.Host
			pathStyle = false
		}
	} else {
		parsed, err := url.Parse(address)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" ||
			parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
			return url.URL{}, errors.New("S3_ENDPOINT must be an HTTP or HTTPS base URL without credentials, query or fragment")
		}
		if strings.IndexFunc(parsed.Hostname(), func(char rune) bool { return char > 127 }) >= 0 {
			return url.URL{}, errors.New("S3_ENDPOINT hostname must use ASCII or Punycode")
		}
		endpoint = *parsed
	}

	// Preserve the previous resolver's interpretation of the configured base path.
	base := endpoint.Path
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	endpoint.Path = base
	endpoint.RawPath = escapeS3Path(base, true)
	if pathStyle {
		endpoint.Path += bucket + "/"
		endpoint.RawPath += escapeS3Path(bucket, false) + "/"
	}
	return endpoint, nil
}

func s3RequestHost(endpoint url.URL) string {
	host := endpoint.Hostname()
	if strings.Contains(host, ":") {
		address, _, _ := strings.Cut(host, "%")
		host = "[" + address + "]"
	}
	port := endpoint.Port()
	if port == "" || (endpoint.Scheme == "http" && port == "80") || (endpoint.Scheme == "https" && port == "443") {
		return host
	}
	return host + ":" + port
}

func isS3DNSLabel(value string) bool {
	if len(value) == 0 || len(value) > 63 || value[0] == '-' || value[len(value)-1] == '-' {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-') {
			return false
		}
	}
	return true
}

func s3DNSSuffix(region string) string {
	switch {
	case strings.HasPrefix(region, "cn-"):
		return "amazonaws.com.cn"
	case strings.HasPrefix(region, "eusc-de-"):
		return "amazonaws.eu"
	case strings.HasPrefix(region, "us-iso-"):
		return "c2s.ic.gov"
	case strings.HasPrefix(region, "us-isob-"):
		return "sc2s.sgov.gov"
	case strings.HasPrefix(region, "eu-isoe-"):
		return "cloud.adc-e.uk"
	case strings.HasPrefix(region, "us-isof-"):
		return "csp.hci.ic.gov"
	default:
		return "amazonaws.com"
	}
}

func (s objectStore) put(ctx context.Context, key string, body []byte) error {
	response, err := s.request(ctx, http.MethodPut, key, body)
	if err != nil {
		return err
	}
	return response.Close()
}

func (s objectStore) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	response, err := s.request(ctx, http.MethodGet, key, nil)
	if err != nil {
		var failure *s3ResponseError
		if errors.As(err, &failure) && failure.status == http.StatusNotFound &&
			(failure.code == "NoSuchKey" || failure.code == "NotFound") {
			return nil, fs.ErrNotExist
		}
		return nil, err
	}
	defer response.Close()
	return io.ReadAll(io.LimitReader(response, limit))
}

func (s objectStore) remove(ctx context.Context, key string) error {
	response, err := s.request(ctx, http.MethodDelete, key, nil)
	if err != nil {
		return err
	}
	return response.Close()
}

func (s objectStore) request(ctx context.Context, method, key string, body []byte) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	objectURL := s.endpoint
	objectURL.Path += s.prefix + key
	objectURL.RawPath += escapeS3Path(s.prefix+key, true)
	address := objectURL.String()
	host := s3RequestHost(objectURL)
	payload := sha256.Sum256(body)
	payloadHash := hex.EncodeToString(payload[:])
	headers := make(http.Header)
	if method == http.MethodPut {
		headers.Set("Content-Type", "application/octet-stream")
		checksum := md5.New()
		if _, err := checksum.Write(body); err == nil {
			headers.Set("Content-MD5", base64.StdEncoding.EncodeToString(checksum.Sum(nil)))
		} else {
			// FIPS-only mode disables MD5. S3 also accepts a SHA-256 checksum for Object Lock uploads.
			headers.Set("X-Amz-Sdk-Checksum-Algorithm", "SHA256")
			headers.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(payload[:]))
		}
	}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Host = host
		req.Header = headers.Clone()
		signS3Request(req, payloadHash, s.credentials, s.region, time.Now())
		if method == http.MethodGet {
			req.Header.Set("Accept-Encoding", "identity")
		}
		resp, err := s.client.Do(req)
		if err == nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return resp.Body, nil
			}
			err = readS3Error(resp)
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if attempt == 2 || !retryableS3Error(err) {
			return nil, fmt.Errorf("S3 %s: %w", method, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 100 * time.Millisecond):
		}
	}
}

type s3ResponseError struct {
	status    int
	code      string
	message   string
	requestID string
	region    string
}

func (e *s3ResponseError) Error() string {
	parts := []string{fmt.Sprintf("HTTP %d", e.status)}
	for _, value := range []string{e.code, e.message} {
		if value != "" {
			parts = append(parts, value)
		}
	}
	if e.requestID != "" {
		parts = append(parts, "request ID "+e.requestID)
	}
	if e.region != "" {
		parts = append(parts, "bucket region "+e.region)
	}
	return strings.Join(parts, ": ")
}

func readS3Error(resp *http.Response) error {
	defer resp.Body.Close()
	failure := &s3ResponseError{
		status:    resp.StatusCode,
		requestID: resp.Header.Get("X-Amz-Request-Id"),
		region:    resp.Header.Get("X-Amz-Bucket-Region"),
	}
	const maxErrorBody = 64 << 10
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody+1))
	if err != nil || len(body) > maxErrorBody {
		return failure
	}
	if len(bytes.TrimSpace(body)) == 0 && resp.StatusCode == http.StatusNotFound {
		failure.code = "NotFound"
		return failure
	}
	var payload struct {
		XMLName   xml.Name `xml:"Error"`
		Code      string   `xml:"Code"`
		Message   string   `xml:"Message"`
		RequestID string   `xml:"RequestId"`
	}
	if xml.Unmarshal(body, &payload) == nil {
		failure.code = strings.TrimSpace(payload.Code)
		failure.message = strings.TrimSpace(payload.Message)
		if failure.requestID == "" {
			failure.requestID = payload.RequestID
		}
	}
	return failure
}

func retryableS3Error(err error) bool {
	var response *s3ResponseError
	if errors.As(err, &response) {
		switch response.status {
		case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return response.code == "SlowDown" || response.code == "RequestTimeout"
	}
	var network net.Error
	return errors.Is(err, syscall.ECONNRESET) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		(errors.As(err, &network) && network.Timeout())
}
