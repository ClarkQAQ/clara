package cache

import "time"

type Policy uint8

const (
	Session Policy = iota
	APIKey
	Account
	ModelCatalog
	Model
	Channel
	Discovery
	Blob
	SpeechAddress
	TelegramIdentity
)

const (
	BlobObjectMaxBytes = 256 << 10
	BlobMinWeight      = 4 << 10
)

type limits struct {
	ttl    time.Duration
	size   int
	weight uint64
}

var policies = [...]limits{
	Session:          {ttl: 30 * time.Second, size: 16_384},
	APIKey:           {ttl: 30 * time.Second, size: 8_192},
	Account:          {ttl: time.Minute, size: 4_096},
	ModelCatalog:     {ttl: time.Minute, size: 2},
	Model:            {ttl: time.Minute, size: 256},
	Channel:          {ttl: time.Minute, size: 128},
	Discovery:        {ttl: 5 * time.Minute, size: 24},
	Blob:             {ttl: 5 * time.Minute, weight: 32 << 20},
	SpeechAddress:    {ttl: time.Minute, size: 1},
	TelegramIdentity: {ttl: 15 * time.Minute, size: 1},
}
