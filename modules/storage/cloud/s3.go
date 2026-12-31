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
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"clara/internal/config"
	"clara/internal/selected/settings/cloud"
	"clara/pkg/util/httputil"
	"clara/pkg/util/transferidle"
)

type objectStore struct {
	settings       *runtimesettings.Store
	client         *http.Client
	address        string
	bucket         string
	endpoint       url.URL
	publicEndpoint url.URL
	cdnEndpoint    *url.URL
	cdnSigningHost string
	prefix         string
	region         string
	credentials    s3Credentials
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
	publicEndpoint := endpoint
	if cfg.S3PublicEndpoint != "" {
		publicEndpoint, err = s3BucketEndpoint("S3_PUBLIC_ENDPOINT", cfg.S3PublicEndpoint, region, cfg.S3Bucket)
		if err != nil {
			return nil, err
		}
	}
	if cfg.S3PublicEndpoint != "" || cfg.S3UploadMode == "presigned" ||
		(cfg.S3DownloadMode == "redirect" && (cfg.S3CDNURL == "" || !cfg.S3CDNSigned)) {
		setting := "S3_PUBLIC_ENDPOINT"
		if cfg.S3PublicEndpoint == "" {
			setting = "S3_ENDPOINT"
		}
		if err := validateS3BrowserEndpoint(setting, publicEndpoint); err != nil {
			return nil, err
		}
	}
	var cdnEndpoint *url.URL
	if cfg.S3CDNURL != "" {
		cdn, err := parseS3BaseURL("S3_CDN_URL", cfg.S3CDNURL)
		if err != nil {
			return nil, err
		}
		cdn = s3BasePath(cdn)
		if err := validateS3BrowserEndpoint("S3_CDN_URL", cdn); err != nil {
			return nil, err
		}
		cdnEndpoint = &cdn
	}
	if err := validateS3Delivery(cfg); err != nil {
		return nil, err
	}
	prefix := strings.Trim(cfg.S3Prefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	return objectStore{
		client: &http.Client{Transport: httputil.Transport(), CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		address:        cfg.S3Endpoint,
		bucket:         cfg.S3Bucket,
		endpoint:       endpoint,
		publicEndpoint: publicEndpoint,
		cdnEndpoint:    cdnEndpoint,
		cdnSigningHost: cfg.S3CDNSigningHost,
		prefix:         prefix,
		region:         region,
		credentials: s3Credentials{
			accessKeyID:     cfg.S3AccessKeyID,
			secretAccessKey: cfg.S3SecretAccessKey,
			sessionToken:    cfg.S3SessionToken,
		},
	}, nil
}

func validateS3Delivery(cfg config.Env) error {
	switch cfg.S3DownloadMode {
	case "", "relay", "redirect":
	default:
		return errors.New("S3_DOWNLOAD_MODE must be relay or redirect")
	}
	switch cfg.S3UploadMode {
	case "", "relay", "presigned":
	default:
		return errors.New("S3_UPLOAD_MODE must be relay or presigned")
	}
	if cfg.S3PresignTTL != 0 && (cfg.S3PresignTTL < time.Second || cfg.S3PresignTTL > 7*24*time.Hour) {
		return errors.New("S3_PRESIGN_TTL must be between one second and seven days")
	}
	if cfg.S3CDNURL != "" && !cfg.S3CDNSigned {
		if !isS3BucketName(cfg.S3CDNPublicBucket) || strings.EqualFold(cfg.S3CDNPublicBucket, cfg.S3Bucket) {
			return errors.New("unsigned S3 CDN requires S3_CDN_PUBLIC_BUCKET to name a separate bucket")
		}
	}
	if host := cfg.S3CDNSigningHost; host != "" {
		parsed, err := url.Parse("https://" + host)
		if err != nil || parsed.Host != host || !validS3BrowserHost(*parsed) {
			return errors.New("S3_CDN_SIGNING_HOST must be a hostname with an optional port")
		}
	}
	return nil
}

func validateS3BrowserEndpoint(setting string, endpoint url.URL) error {
	if !validS3BrowserHost(endpoint) {
		return fmt.Errorf("%s must have a browser-compatible hostname and port", setting)
	}
	if _, err := s3BrowserURL(endpoint, ""); err != nil {
		return fmt.Errorf("%s: %w", setting, err)
	}
	return nil
}

func validS3BrowserHost(address url.URL) bool {
	if port := address.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return false
		}
	}
	host := address.Hostname()
	if net.ParseIP(host) != nil {
		return true
	}
	return host != "" && strings.IndexFunc(host, func(char rune) bool {
		alphanumeric := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9'
		return !alphanumeric && !strings.ContainsRune(".-_", char)
	}) < 0
}

func s3Endpoint(address, region, bucket string) (url.URL, error) {
	return s3BucketEndpoint("S3_ENDPOINT", address, region, bucket)
}

func s3BucketEndpoint(setting, address, region, bucket string) (url.URL, error) {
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
		var err error
		endpoint, err = parseS3BaseURL(setting, address)
		if err != nil {
			return url.URL{}, err
		}
	}

	// Preserve the previous resolver's interpretation of the configured base path.
	endpoint = s3BasePath(endpoint)
	if pathStyle {
		endpoint.Path += bucket + "/"
		endpoint.RawPath += escapeS3Path(bucket, false) + "/"
	}
	return endpoint, nil
}

func parseS3BaseURL(setting, address string) (url.URL, error) {
	parsed, err := url.Parse(address)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return url.URL{}, fmt.Errorf("%s must be an HTTP or HTTPS base URL without credentials, query or fragment", setting)
	}
	if strings.IndexFunc(parsed.Hostname(), func(char rune) bool { return char > 127 }) >= 0 {
		return url.URL{}, fmt.Errorf("%s hostname must use ASCII or Punycode", setting)
	}
	return *parsed, nil
}

func s3BasePath(endpoint url.URL) url.URL {
	if !strings.HasSuffix(endpoint.Path, "/") {
		endpoint.Path += "/"
	}
	endpoint.RawPath = escapeS3Path(endpoint.Path, true)
	return endpoint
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
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' {
			continue
		}
		return false
	}
	return true
}

func isS3BucketName(bucket string) bool {
	if len(bucket) < 3 || len(bucket) > 63 || net.ParseIP(bucket) != nil {
		return false
	}
	for label := range strings.SplitSeq(bucket, ".") {
		if !isS3DNSLabel(label) {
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
	payload := sha256.Sum256(body)
	var md5Base64 string
	checksum := md5.New()
	if _, err := checksum.Write(body); err == nil {
		md5Base64 = base64.StdEncoding.EncodeToString(checksum.Sum(nil))
	}
	return s.putStream(ctx, key, bytes.NewReader(body), int64(len(body)), hex.EncodeToString(payload[:]), md5Base64)
}

func (s objectStore) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	body, err := s.open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	return io.ReadAll(io.LimitReader(body, limit))
}

func (s objectStore) remove(ctx context.Context, key string) error {
	return s.removeObject(ctx, s.objectKey(key))
}

func (s objectStore) objectKey(key string) string { return s.prefix + key }

func (s objectStore) putStream(ctx context.Context, key string, body io.ReadSeeker, size int64, sha256Hex, md5Base64 string) error {
	return s.putObjectStream(ctx, s.objectKey(key), body, size, sha256Hex, md5Base64)
}

func (s objectStore) putObjectStream(ctx context.Context, key string, body io.ReadSeeker, size int64, sha256Hex, md5Base64 string) error {
	checksum, err := hex.DecodeString(sha256Hex)
	if err != nil || len(checksum) != sha256.Size || size < 0 || (size > 0 && body == nil) {
		return errors.New("invalid S3 upload metadata")
	}
	headers := make(http.Header)
	headers.Set("Content-Type", "application/octet-stream")
	if md5Base64 != "" {
		headers.Set("Content-MD5", md5Base64)
	} else {
		// FIPS-only mode disables MD5. S3 also accepts a SHA-256 checksum for Object Lock uploads.
		headers.Set("X-Amz-Sdk-Checksum-Algorithm", "SHA256")
		headers.Set("X-Amz-Checksum-Sha256", base64.StdEncoding.EncodeToString(checksum))
	}
	payload := s3Payload{body: body, size: size, hash: strings.ToLower(sha256Hex)}
	response, err := s.request(ctx, s.endpoint, http.MethodPut, key, headers, payload)
	if err != nil {
		return err
	}
	return response.Body.Close()
}

func (s objectStore) open(ctx context.Context, key string) (io.ReadCloser, error) {
	response, err := s.getObject(ctx, s.objectKey(key))
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (s objectStore) openRange(ctx context.Context, key string, size, offset, length int64) (io.ReadCloser, error) {
	last := offset + length - 1
	headers := make(http.Header)
	headers.Set("Range", fmt.Sprintf("bytes=%d-%d", offset, last))
	response, err := s.request(ctx, s.endpoint, http.MethodGet, s.objectKey(key), headers, s3Payload{})
	if err != nil {
		return nil, s3ObjectError(err)
	}
	expected := fmt.Sprintf("bytes %d-%d/%d", offset, last, size)
	if response.StatusCode != http.StatusPartialContent || response.Header.Get("Content-Range") != expected || response.ContentLength != length {
		return nil, errors.Join(errors.New("unexpected S3 range response"), response.Body.Close())
	}
	return response.Body, nil
}

func (s objectStore) getObject(ctx context.Context, key string) (*http.Response, error) {
	response, err := s.request(ctx, s.endpoint, http.MethodGet, key, nil, s3Payload{})
	return response, s3ObjectError(err)
}

func (s objectStore) headObject(ctx context.Context, key string) (http.Header, error) {
	response, err := s.request(ctx, s.endpoint, http.MethodHead, key, nil, s3Payload{})
	if err != nil {
		return nil, s3ObjectError(err)
	}
	return response.Header, response.Body.Close()
}

func s3ObjectError(err error) error {
	var failure *s3ResponseError
	if errors.As(err, &failure) && failure.status == http.StatusNotFound &&
		(failure.code == "NoSuchKey" || failure.code == "NotFound") {
		return fs.ErrNotExist
	}
	return err
}

func (s objectStore) removeObject(ctx context.Context, key string) error {
	return s.removeAtEndpoint(ctx, s.endpoint, key)
}

func (s objectStore) removeFromBucket(ctx context.Context, bucket, key string) error {
	endpoint, err := s3Endpoint(s.address, s.region, bucket)
	if err != nil {
		return err
	}
	return s.removeAtEndpoint(ctx, endpoint, key)
}

func (s objectStore) removeAtEndpoint(ctx context.Context, endpoint url.URL, key string) error {
	response, err := s.request(ctx, endpoint, http.MethodDelete, key, nil, s3Payload{})
	if err != nil {
		err = s3ObjectError(err)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return response.Body.Close()
}

func s3ObjectURL(endpoint url.URL, key string) url.URL {
	endpoint.Path += key
	endpoint.RawPath += escapeS3Path(key, true)
	return endpoint
}

type s3Payload struct {
	query url.Values
	body  io.ReadSeeker
	size  int64
	hash  string
}

// The HTTP transport may close the body asynchronously. Closing this wrapper
// before retrying keeps the next seek from racing the previous upload.
type s3RequestBody struct {
	mu      sync.Mutex
	reader  io.Reader
	monitor *transferidle.Monitor
	offset  int64
	highest *int64
}

func (b *s3RequestBody) Read(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.reader == nil {
		return 0, net.ErrClosed
	}
	n, err := b.reader.Read(data)
	b.offset += int64(n)
	// A retry seeks the body back to zero. Re-reading the same prefix is
	// not new progress. Close serializes each attempt with the next one.
	if b.monitor != nil && b.offset > *b.highest {
		*b.highest = b.offset
		b.monitor.Progress()
	}
	return n, err
}

func (b *s3RequestBody) Close() error {
	b.mu.Lock()
	b.reader = nil
	b.mu.Unlock()
	return nil
}

func (s objectStore) request(ctx context.Context, endpoint url.URL, method, key string, headers http.Header, payload s3Payload) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	parent := ctx
	var monitor *transferidle.Monitor
	var idle time.Duration
	var highest int64
	client := s.client
	if !transferidle.Owned(ctx) {
		timeout := s.settings.Limits().HTTPTimeout
		if method == http.MethodGet || method == http.MethodPut && payload.body != nil {
			idle = transferidle.Timeout(ctx, timeout)
			if method == http.MethodPut {
				idle = transferidle.UploadTimeout(ctx, timeout)
			}
			ctx, monitor = transferidle.Start(parent, idle)
			defer func() {
				if monitor != nil {
					monitor.Stop()
				}
			}()
		} else {
			c := *client
			c.Timeout = timeout
			client = &c
		}
	}
	objectURL := s3ObjectURL(endpoint, key)
	objectURL.RawQuery = payload.query.Encode()
	address := objectURL.String()
	host := s3RequestHost(objectURL)
	if payload.hash == "" {
		payload.hash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	}

	for attempt := 0; ; attempt++ {
		var body io.Reader
		if payload.size > 0 {
			if _, err := payload.body.Seek(0, io.SeekStart); err != nil {
				return nil, err
			}
			body = io.LimitReader(payload.body, payload.size)
			body = &s3RequestBody{reader: body, monitor: monitor, highest: &highest}
		}
		req, err := http.NewRequestWithContext(ctx, method, address, body)
		if err != nil {
			return nil, err
		}
		req.Host = host
		req.ContentLength = payload.size
		if headers != nil {
			req.Header = headers.Clone()
		}
		signS3Request(req, payload.hash, s.credentials, s.region, time.Now())
		if method == http.MethodGet {
			req.Header.Set("Accept-Encoding", "identity")
		} else if monitor != nil {
			// The transport may buffer the last read. Stop only once the
			// request has actually been written to the connection.
			m := monitor
			req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
				WroteRequest: func(info httptrace.WroteRequestInfo) {
					if info.Err == nil {
						m.Finish()
					}
				},
			}))
		}
		resp, err := client.Do(req)
		if req.Body != nil {
			_ = req.Body.Close()
		}
		if err == nil {
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				if monitor != nil {
					resp.Body = monitor.ReadCloser(resp.Body)
					monitor = nil
				}
				return resp, nil
			}
			err = readS3Error(resp)
		}
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		// Multipart creation and completion are not safe to replay after a lost response.
		if method == http.MethodPost || attempt == 2 || !retryableS3Error(err) {
			return nil, fmt.Errorf("S3 %s: %w", method, err)
		}
		if method == http.MethodPut && monitor != nil && highest == payload.size {
			// A complete attempt may have stopped its timer while waiting
			// for the response. A retry still has to transmit the body.
			monitor.Stop()
			ctx, monitor = transferidle.Start(parent, idle)
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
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
