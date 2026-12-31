// Package mediaconfig provides the processing defaults shared by Cloud and Code.
package mediaconfig

import (
	"sync"

	cachepolicy "clara/internal/cache"
	"clara/pkg/util/cache"
)

const (
	OCRPages    = 5
	SpeechBytes = 16000
	ASRBytes    = 32 << 20
	ASRSeconds  = 600
)

// SpeechAddresses shares the discovery cache across speech clients in this process.
var SpeechAddresses = sync.OnceValue(func() *cache.Cache[string, string] {
	return cache.New[string, string](cachepolicy.SpeechAddress)
})
