package billing

import (
	"errors"
	"math/big"
	"regexp"
	"strings"
)

const amountPrecision = 14

var (
	amountPattern     = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]{1,14})?$`)
	tokenPricePattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,8})?$`)
)

func ValidTokenPrice(value string) bool {
	return tokenPricePattern.MatchString(value)
}

// ToolUnit returns the billing unit and number of units covered by one price.
func ToolUnit(kind string) (string, int64) {
	switch kind {
	case "web_search", "web_fetch", "mcp":
		return "request", 1000
	case "speech":
		return "character", 10000
	case "asr":
		return "second", 3600
	case "image":
		return "image", 1
	case "document_ocr":
		return "page", 1000
	default:
		return "", 0
	}
}

// ParseAmount converts a decimal currency amount to units of 10^-14.
func ParseAmount(value string) (*big.Int, error) {
	whole, _, _ := strings.Cut(strings.TrimPrefix(value, "-"), ".")
	if len(value) > 80 || len(whole) > 64 {
		return nil, errors.New("Invalid amount format")
	}
	return parseAmount(value)
}

func parseAmount(value string) (*big.Int, error) {
	if !amountPattern.MatchString(value) {
		return nil, errors.New("Invalid amount format")
	}
	whole, fraction, _ := strings.Cut(value, ".")
	digits := whole + fraction + strings.Repeat("0", amountPrecision-len(fraction))
	units, _ := new(big.Int).SetString(digits, 10)
	return units, nil
}

func FormatAmount(units *big.Int) string {
	digits := new(big.Int).Abs(units).String()
	if len(digits) <= amountPrecision {
		digits = strings.Repeat("0", amountPrecision+1-len(digits)) + digits
	}
	position := len(digits) - amountPrecision
	result := digits[:position]
	if fraction := strings.TrimRight(digits[position:], "0"); fraction != "" {
		result += "." + fraction
	}
	if units.Sign() < 0 {
		return "-" + result
	}
	return result
}

// RequestAmount uses per-million-token prices and keeps the full precision of
// a single token charged at the smallest supported unit price.
func RequestAmount(input, cached, output int64, inputPrice, cachePrice, outputPrice string) (string, error) {
	if input < 0 || output < 0 || cached < 0 || cached > input {
		return "", errors.New("Invalid token usage")
	}
	if cachePrice == "" {
		cachePrice = inputPrice
	}
	var total big.Int
	for _, component := range []struct {
		tokens int64
		price  string
	}{{input - cached, inputPrice}, {cached, cachePrice}, {output, outputPrice}} {
		if !ValidTokenPrice(component.price) {
			return "", errors.New("Invalid token price format")
		}
		price, err := ParseAmount(component.price)
		if err != nil {
			return "", err
		}
		total.Add(&total, price.Mul(price, big.NewInt(component.tokens)))
	}
	return FormatAmount(total.Quo(&total, big.NewInt(1_000_000))), nil
}
