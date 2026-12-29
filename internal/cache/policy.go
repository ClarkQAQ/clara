// Package cache defines cache policies for Clara services.
package cache

import (
	"time"

	"clara/pkg/util/cache"
)

const (
	BlobObjectMaxBytes = 256 << 10
	BlobMinWeight      = 4 << 10
)

var (
	Session       = cache.Policy{TTL: 30 * time.Second, Size: 16_384}
	APIKey        = cache.Policy{TTL: 30 * time.Second, Size: 8_192}
	Account       = cache.Policy{TTL: time.Minute, Size: 4_096}
	ModelCatalog  = cache.Policy{TTL: time.Minute, Size: 2}
	Model         = cache.Policy{TTL: time.Minute, Size: 256}
	Channel       = cache.Policy{TTL: time.Minute, Size: 128}
	Discovery     = cache.Policy{TTL: 5 * time.Minute, Size: 24}
	Blob          = cache.Policy{TTL: 5 * time.Minute, Weight: 32 << 20}
	SpeechAddress = cache.Policy{TTL: time.Minute, Size: 128}
)
