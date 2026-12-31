package payment

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	productionGateway = "https://openapi.alipay.com/gateway.do"
	sandboxGateway    = "https://openapi-sandbox.dl.alipaydev.com/gateway.do"
	// Vibe Pay accepts time_expire from one minute to 15 days.
	MinimumLifetime = time.Minute
	RefundInterval  = 3 * time.Second
	// Alipay recommends waiting at least 10 seconds for refund query visibility.
	RefundQueryDelay = 10 * time.Second
)

var (
	china          = time.FixedZone("CST", 8*3600)
	ErrCredentials = errors.New("invalid Alipay RSA2 credentials")
	ErrResponse    = errors.New("unverified Alipay response")
	ErrUnknown     = errors.New("Alipay transaction status unknown") //nolint:staticcheck // ST1005 exempts proper nouns such as Alipay.
)

type VibePay struct {
	AppID, SellerID string
	Sandbox         bool
	Client          *http.Client
	Now             func() time.Time
	private         *rsa.PrivateKey
	public          *rsa.PublicKey
}

var _ Provider = (*VibePay)(nil)

func decodeKey(key string) []byte {
	if block, _ := pem.Decode([]byte(key)); block != nil {
		return block.Bytes
	}
	data, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(key), ""))
	if err != nil {
		return nil
	}
	return data
}

func NewVibePay(appID, sellerID string, sandbox bool, privateKey, publicKey string) (*VibePay, error) {
	raw := decodeKey(privateKey)
	private, err := x509.ParsePKCS1PrivateKey(raw)
	if err != nil {
		k, err := x509.ParsePKCS8PrivateKey(raw)
		if err != nil {
			return nil, ErrCredentials
		}
		private, _ = k.(*rsa.PrivateKey)
	}
	k, err := x509.ParsePKIXPublicKey(decodeKey(publicKey))
	public, ok := k.(*rsa.PublicKey)
	if err != nil || !ok || private == nil || appID == "" || sellerID == "" {
		return nil, ErrCredentials
	}
	return &VibePay{AppID: appID, SellerID: sellerID, Sandbox: sandbox, private: private, public: public, Now: time.Now, Client: http.DefaultClient}, nil
}

func (*VibePay) SupportsAutomatic() bool { return false }

func (a *VibePay) gateway() string {
	if a.Sandbox {
		return sandboxGateway
	}
	return productionGateway
}

// Sign the decoded values. sign_type belongs to requests only.
func signContent(values url.Values, notify bool) []byte {
	keys := make([]string, 0, len(values))
	for key := range values {
		if key != "sign" && (!notify || key != "sign_type") && values.Get(key) != "" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = k + "=" + values.Get(k)
	}
	return []byte(strings.Join(keys, "&"))
}

func (a *VibePay) verify(data []byte, signature string) bool {
	sig, err := base64.StdEncoding.DecodeString(signature)
	digest := sha256.Sum256(data)
	return err == nil && rsa.VerifyPKCS1v15(a.public, crypto.SHA256, digest[:], sig) == nil
}

func (a *VibePay) params(method string, biz map[string]string, notifyURL, returnURL string) (url.Values, error) {
	payload, err := json.Marshal(biz)
	if err != nil {
		return nil, err
	}
	values := url.Values{
		"app_id": {a.AppID}, "method": {method}, "charset": {"utf-8"}, "format": {"JSON"}, "sign_type": {"RSA2"},
		"version": {"1.0"}, "timestamp": {a.Now().In(china).Format(time.DateTime)}, "biz_content": {string(payload)},
	}
	if notifyURL != "" {
		values.Set("notify_url", notifyURL)
	}
	if returnURL != "" {
		values.Set("return_url", returnURL)
	}
	digest := sha256.Sum256(signContent(values, false))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.private, crypto.SHA256, digest[:])
	if err != nil {
		return nil, err
	}
	values.Set("sign", base64.StdEncoding.EncodeToString(sig))
	return values, nil
}

func (a *VibePay) Create(_ context.Context, r Request) (Result, error) {
	expires := time.UnixMilli(r.ExpiresAt).In(china).Truncate(time.Second)
	remaining := expires.Sub(a.Now().Truncate(time.Second))
	if r.Automatic || r.Currency != "CNY" || remaining < MinimumLifetime || remaining > 15*24*time.Hour {
		return Result{}, errors.New("unsupported Vibe Pay order")
	}
	values, err := a.params("alipay.trade.page.pay", map[string]string{
		"product_code": "FAST_INSTANT_TRADE_PAY", "out_trade_no": r.ID, "seller_id": a.SellerID,
		"subject": r.Subject, "total_amount": r.Amount, "time_expire": expires.Format(time.DateTime),
	}, r.NotifyURL, r.ReturnURL)
	if err != nil {
		return Result{}, err
	}
	return Result{ID: r.ID, State: Pending, RedirectURL: a.gateway() + "?" + values.Encode()}, nil
}

type alipayResponse struct {
	Code         string      `json:"code"`
	SubCode      string      `json:"sub_code"`
	Order        string      `json:"out_trade_no"`
	Trade        string      `json:"trade_no"`
	Amount       json.Number `json:"total_amount"`
	Status       string      `json:"trade_status"`
	Paid         string      `json:"send_pay_date"`
	Refund       string      `json:"out_request_no"`
	RefundAmount json.Number `json:"refund_amount"`
	RefundStatus string      `json:"refund_status"`
	FundChange   string      `json:"fund_change"`
	Seller       string      `json:"seller_id"`
	App          string      `json:"app_id"`
}

func (a *VibePay) call(ctx context.Context, method string, biz map[string]string) (alipayResponse, error) {
	var result alipayResponse
	form, err := a.params(method, biz, "", "")
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.gateway(), strings.NewReader(form.Encode()))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded;charset=utf-8")
	res, err := a.Client.Do(req)
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result, ErrUnknown
	}
	var envelope map[string]json.RawMessage
	if err := json.NewDecoder(res.Body).Decode(&envelope); err != nil {
		return result, err
	}
	raw := envelope[strings.ReplaceAll(method, ".", "_")+"_response"]
	var sign string
	if json.Unmarshal(envelope["sign"], &sign) != nil || !a.verify(raw, sign) || json.Unmarshal(raw, &result) != nil ||
		result.Order != "" && result.Order != biz["out_trade_no"] || result.App != "" && result.App != a.AppID ||
		result.Seller != "" && result.Seller != a.SellerID {
		return result, ErrResponse
	}
	return result, nil
}

func tradeResult(id, trade, amount, status, paid string) (Result, error) {
	r := Result{ID: id, Transaction: trade, Amount: amount}
	if id == "" || trade == "" || amount == "" {
		return Result{}, ErrResponse
	}
	if paid != "" {
		at, err := time.ParseInLocation(time.DateTime, paid, china)
		if err != nil {
			return Result{}, ErrResponse
		}
		r.PaidAt = at.UnixMilli()
	}
	switch status {
	case "WAIT_BUYER_PAY":
		r.State = Pending
	case "TRADE_SUCCESS", "TRADE_FINISHED":
		r.State = Succeeded
	case "TRADE_CLOSED":
		r.State = Canceled
		r.Refunded = paid != ""
	default:
		return Result{}, ErrUnknown
	}
	return r, nil
}

func (a *VibePay) Notification(req *http.Request) (Result, error) {
	if req.Method != http.MethodPost || req.ParseForm() != nil {
		return Result{}, ErrResponse
	}
	v := req.PostForm
	for _, values := range v {
		if len(values) != 1 {
			return Result{}, ErrResponse
		}
	}
	if v.Get("sign_type") != "RSA2" || v.Get("app_id") != a.AppID || v.Get("seller_id") != a.SellerID ||
		!a.verify(signContent(v, true), v.Get("sign")) {
		return Result{}, ErrResponse
	}
	r, err := tradeResult(v.Get("out_trade_no"), v.Get("trade_no"), v.Get("total_amount"), v.Get("trade_status"), v.Get("gmt_payment"))
	r.Refunded = r.Refunded || v.Get("gmt_refund") != "" || v.Get("out_biz_no") != "" || v.Get("refund_fee") != ""
	return r, err
}

func (a *VibePay) Query(ctx context.Context, id string) (Result, error) {
	v, err := a.call(ctx, "alipay.trade.query", map[string]string{"out_trade_no": id})
	if err != nil {
		return Result{}, err
	}
	if v.Code == "40004" && v.SubCode == "ACQ.TRADE_NOT_EXIST" {
		return Result{ID: id, State: Missing}, nil
	}
	if v.Code != "10000" {
		return Result{}, ErrUnknown
	}
	return tradeResult(v.Order, v.Trade, v.Amount.String(), v.Status, v.Paid)
}

func (a *VibePay) Cancel(ctx context.Context, id string) (Result, error) {
	v, err := a.call(ctx, "alipay.trade.close", map[string]string{"out_trade_no": id})
	if err != nil {
		return Result{}, err
	}
	if v.Code != "10000" || v.Order != id {
		return Result{}, ErrUnknown
	}
	return Result{ID: id, Transaction: v.Trade, State: Canceled}, nil
}

func (a *VibePay) Refund(ctx context.Context, r Refund) (Result, error) {
	v, err := a.call(ctx, "alipay.trade.refund", map[string]string{"out_trade_no": r.PaymentID, "out_request_no": r.ID, "refund_amount": r.Amount})
	if err != nil {
		return Result{}, err
	}
	result := Result{ID: r.ID, Transaction: v.Trade, State: Processing}
	if v.Refund != "" && v.Refund != r.ID {
		return Result{}, ErrResponse
	}
	if v.Code == "10000" && v.FundChange == "Y" && v.Order == r.PaymentID && v.Trade != "" {
		result.State = Succeeded
	} else if v.Code == "40004" {
		// A transport or system error may follow an actual transfer.
		switch v.SubCode {
		case "ACQ.TRADE_HAS_FINISHED", "ACQ.TRADE_NOT_ALLOW_REFUND", "ACQ.BUYER_NOT_EXIST", "ACQ.SELLER_BALANCE_NOT_ENOUGH", "ACQ.REFUND_AMT_NOT_EQUAL_TOTAL", "ACQ.REFUND_FEE_ERROR":
			result.State = Failed
		}
	}
	return result, nil
}

func (a *VibePay) QueryRefund(ctx context.Context, r Refund) (Result, error) {
	v, err := a.call(ctx, "alipay.trade.fastpay.refund.query", map[string]string{"out_trade_no": r.PaymentID, "out_request_no": r.ID})
	if err != nil {
		return Result{}, err
	}
	result := Result{ID: r.ID, Transaction: v.Trade, State: Processing, Amount: v.RefundAmount.String()}
	if v.Code != "10000" {
		return result, ErrUnknown
	}
	if v.Refund != "" && v.Refund != r.ID {
		return Result{}, ErrResponse
	}
	switch v.RefundStatus {
	case "REFUND_SUCCESS":
		if v.Refund != r.ID || v.Order != r.PaymentID || v.Trade == "" || result.Amount == "" {
			return Result{}, ErrResponse
		}
		result.State = Succeeded
	case "":
		result.State = Missing
	}
	return result, nil
}
