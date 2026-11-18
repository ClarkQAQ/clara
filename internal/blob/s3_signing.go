package blob

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sort"
	"strings"
	"time"
)

type s3Credentials struct {
	accessKeyID     string
	secretAccessKey string
	sessionToken    string
}

func signS3Request(req *http.Request, payloadHash string, credentials s3Credentials, region string, now time.Time) {
	const algorithm = "AWS4-HMAC-SHA256"
	timestamp := now.UTC().Format("20060102T150405Z")
	date := timestamp[:8]
	req.Header.Set("X-Amz-Date", timestamp)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if credentials.sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", credentials.sessionToken)
	}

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

	signedHeaders := strings.Join(headers, ";")
	canonicalRequest := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), "", canonicalHeaders.String(), signedHeaders, payloadHash,
	}, "\n")
	requestHash := sha256.Sum256([]byte(canonicalRequest))
	scope := date + "/" + region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{algorithm, timestamp, scope, hex.EncodeToString(requestHash[:])}, "\n")
	key := s3HMAC([]byte("AWS4"+credentials.secretAccessKey), date)
	key = s3HMAC(key, region)
	key = s3HMAC(key, "s3")
	key = s3HMAC(key, "aws4_request")
	signature := hex.EncodeToString(s3HMAC(key, stringToSign))
	req.Header.Set("Authorization", algorithm+" Credential="+credentials.accessKeyID+"/"+scope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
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
