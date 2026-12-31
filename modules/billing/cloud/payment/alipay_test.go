package payment

import (
	"crypto/rsa"
	"crypto/x509"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestVibePayNotificationSignature(t *testing.T) {
	// OpenSSL signed the sorted UTF-8 fields with the decoded subject "套餐 + 充值".
	const publicKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA5tLW2wySAMx+qdClvifLbMNVY5kbGIpsoNxwnEFUfu1D6o1PmwQOnRc+KLXM/UcA6g2iDT5jMVq2nI+a7VxGLSQsgpr+ydoDzJzxFIsscP1fHHJJ2kRf/CKsb7ymnyZLe6uWP8ITqp0v2rWsNwWAXvbefENtTXil1noHv3ZK0TjYBEv88CgLjXlqeppqJBcqUkftqjAhD1ptBw9/PpUipak9bCml+F48cXwCRcm6mR8PUnNDzER4XZNTGH8itH1N5QXqgMNmqki02tjjMoOGpeiXwUHSPZ147dpG+8w8vxHN/1NrEUS2FudyCLjNf8VGl+TIKWfvrIWsjbPHjF+a8wIDAQAB"
	const signature = "CYS8u7VoykvyDsBVqh/0Jj5+AwbhFLoFCbtwPpH1yLv6pxo1pD8c0osXh5v2rCEwSIYTblUIlyYWJPHeySqjdYXZmpmrheg3GGGP4JQh6q5TiToVeqc6j2mcOcl2ch/fvkdYIWRIzfLAHoY1zD4135UNB029vna0OuUc0nFN0JiORc1NOMTFZ2Mi86o5F+KgyT5xJdlgRq0vbdZ8BjY82u58wJDMhmpsXBzZSmk1VnEm8VDiyuCGWaAjPoX3RXvQmwUmg+x1K8u53BeZewRg49St/P/HwaVH2oHiQ1StwuL03nVe73JSu2gIcqvXOT4lQ07WJ1m94MJA8VtAEeouLQ=="
	const form = "trade_status=TRADE_SUCCESS&trade_no=20260203001&app_id=20260001&sign_type=RSA2&" +
		"subject=%E5%A5%97%E9%A4%90+%2B+%E5%85%85%E5%80%BC&total_amount=90.00&seller_id=20880001&" +
		"out_trade_no=order_42&gmt_payment=2026-02-03+08%3A00%3A03&sign="
	key, err := x509.ParsePKIXPublicKey(decodeKey(publicKey))
	if err != nil {
		t.Fatal(err)
	}
	p := VibePay{AppID: "20260001", SellerID: "20880001", public: key.(*rsa.PublicKey)}
	notify := func(body string) (Result, error) {
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/", strings.NewReader(body+url.QueryEscape(signature)))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		return p.Notification(req)
	}
	result, err := notify(form)
	if err != nil || result.State != Succeeded || result.ID != "order_42" || result.Amount != "90.00" ||
		result.PaidAt != time.Date(2026, 2, 3, 0, 0, 3, 0, time.UTC).UnixMilli() {
		t.Fatalf("notification: %+v, %v", result, err)
	}
	if _, err := notify(strings.Replace(form, "%2B", "+", 1)); !errors.Is(err, ErrResponse) {
		t.Fatalf("changed subject: %v", err)
	}
}
