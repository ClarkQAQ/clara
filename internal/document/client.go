// Package document provides page-based recognition of Cloud workspace files.
package document

import (
	"context"
	"errors"
	"strings"
)

const (
	Text         = "text_recognition"
	Layout       = "rich_layout_recognition"
	MaxFileBytes = 100 << 20
)

type Request struct {
	Name, Purpose string
	Data          []byte
}

type Page struct {
	Number       int    `json:"page"`
	Text         string `json:"text"`
	FinishReason string `json:"finish_reason"`
}

type Recognizer interface {
	Recognize(context.Context, Request) ([]Page, error)
}

func New(provider, endpoint, secret string) (Recognizer, error) {
	switch provider {
	case "deepseek":
		if secret = strings.TrimSpace(secret); secret == "" {
			return nil, errors.New("DeepSeek OCR requires an API key")
		}
		endpoint = strings.TrimSuffix(strings.TrimRight(endpoint, "/"), "/v1")
		if endpoint == "" {
			endpoint = "https://api.deepseek.com"
		}
		return &deepSeek{url: endpoint + "/v1/tools/ocr", secret: secret}, nil
	default:
		return nil, errors.New("unsupported document provider")
	}
}
