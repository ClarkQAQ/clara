package blob

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const s3SigningAlgorithm = "AWS4-HMAC-SHA256"

type s3Credentials struct {
	accessKeyID     string
	secretAccessKey string
	sessionToken    string
}

func signS3Request(req *http.Request, payloadHash string, credentials s3Credentials, region string, now time.Time) {
	timestamp := now.UTC().Format("20060102T150405Z")
	req.Header.Set("X-Amz-Date", timestamp)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if credentials.sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", credentials.sessionToken)
	}
	canonicalHeaders, signedHeaders := s3CanonicalHeaders(req)
	scope := s3Scope(timestamp, region)
	signature := s3Signature(req, canonicalS3Query(req.URL.Query()), canonicalHeaders, signedHeaders, payloadHash, timestamp, scope, region, credentials.secretAccessKey)
	req.Header.Set("Authorization", s3SigningAlgorithm+" Credential="+credentials.accessKeyID+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
}

func presignS3Request(req *http.Request, query url.Values, ttl time.Duration, credentials s3Credentials, region string, now time.Time) (string, error) {
	if ttl < time.Second || ttl > 7*24*time.Hour {
		return "", errors.New("S3 presigned URL expiry must be between one second and seven days")
	}
	params := req.URL.Query()
	for name, values := range query {
		params[name] = values
	}
	timestamp := now.UTC().Format("20060102T150405Z")
	scope := s3Scope(timestamp, region)
	canonicalHeaders, signedHeaders := s3CanonicalHeaders(req)
	params.Set("X-Amz-Algorithm", s3SigningAlgorithm)
	params.Set("X-Amz-Credential", credentials.accessKeyID+"/"+scope)
	params.Set("X-Amz-Date", timestamp)
	params.Set("X-Amz-Expires", strconv.FormatInt(int64(ttl/time.Second), 10))
	params.Set("X-Amz-SignedHeaders", signedHeaders)
	params.Del("X-Amz-Signature")
	params.Del("X-Amz-Security-Token")
	if credentials.sessionToken != "" {
		params.Set("X-Amz-Security-Token", credentials.sessionToken)
	}
	canonicalQuery := canonicalS3Query(params)
	signature := s3Signature(req, canonicalQuery, canonicalHeaders, signedHeaders, "UNSIGNED-PAYLOAD", timestamp, scope, region, credentials.secretAccessKey)
	target := *req.URL
	target.RawQuery = canonicalQuery + "&X-Amz-Signature=" + signature
	return target.String(), nil
}

func s3CanonicalHeaders(req *http.Request) (string, string) {
	headers := []string{"host"}
	for name := range req.Header {
		name = strings.ToLower(name)
		if name != "host" && name != "authorization" {
			headers = append(headers, name)
		}
	}
	sort.Strings(headers)
	var canonicalHeaders strings.Builder
	for _, name := range headers {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		if name == "host" {
			canonicalHeaders.WriteString(req.Host)
		} else {
			for index, value := range req.Header.Values(name) {
				if index > 0 {
					canonicalHeaders.WriteByte(',')
				}
				canonicalHeaders.WriteString(strings.Join(strings.Fields(value), " "))
			}
		}
		canonicalHeaders.WriteByte('\n')
	}
	return canonicalHeaders.String(), strings.Join(headers, ";")
}

func s3Scope(timestamp, region string) string {
	return timestamp[:8] + "/" + region + "/s3/aws4_request"
}

func s3Signature(req *http.Request, query, canonicalHeaders, signedHeaders, payloadHash, timestamp, scope, region, secret string) string {
	canonicalRequest := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), query, canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	requestHash := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{s3SigningAlgorithm, timestamp, scope, hex.EncodeToString(requestHash[:])}, "\n")
	key := s3HMAC([]byte("AWS4"+secret), timestamp[:8])
	key = s3HMAC(key, region)
	key = s3HMAC(key, "s3")
	key = s3HMAC(key, "aws4_request")
	return hex.EncodeToString(s3HMAC(key, stringToSign))
}

func canonicalS3Query(query url.Values) string {
	type pair struct{ name, value string }
	var pairs []pair
	for name, values := range query {
		encodedName := escapeS3Path(name, false)
		for _, value := range values {
			pairs = append(pairs, pair{encodedName, escapeS3Path(value, false)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].name != pairs[j].name {
			return pairs[i].name < pairs[j].name
		}
		return pairs[i].value < pairs[j].value
	})
	var encoded strings.Builder
	for index, pair := range pairs {
		if index > 0 {
			encoded.WriteByte('&')
		}
		encoded.WriteString(pair.name)
		encoded.WriteByte('=')
		encoded.WriteString(pair.value)
	}
	return encoded.String()
}

func s3HMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(value))
	return mac.Sum(nil)
}

func escapeS3Path(value string, keepSlash bool) string {
	const digits = "0123456789ABCDEF"
	var path strings.Builder
	path.Grow(len(value))
	for index := range len(value) {
		char := value[index]
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' ||
			char == '-' || char == '_' || char == '.' || char == '~' || (keepSlash && char == '/') {
			path.WriteByte(char)
			continue
		}
		path.WriteByte('%')
		path.WriteByte(digits[char>>4])
		path.WriteByte(digits[char&15])
	}
	return path.String()
}
