// Package zarinpal is the gateway of Zarinpal, https://www.zarinpal.com.
//
// It takes payments in rials, through the REST API of Zarinpal, its sandbox,
// or its older SOAP API for ZarinGate. It tells the status of payments, and
// refunds them in whole within the time Zarinpal allows.
package zarinpal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/soap"
)

// Name is the name of the gateway.
const Name = "zarinpal"

// Mode selects the API of Zarinpal.
type Mode int

// The modes of the gateway.
const (
	Normal    Mode = iota // the REST API
	Sandbox               // the sandbox of the REST API, for tests
	ZarinGate             // the SOAP API, which sends the payer to the bank right away
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required
	CallbackURL string // where Zarinpal sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using zarinpal"
	Mode        Mode
	HTTPClient  *http.Client // nil means a client that gives up after 30 seconds
}

type endpoints struct {
	request, verify, inquiry, reverse, soap, startPay string
}

var modes = map[Mode]endpoints{
	Normal: {
		request:  "https://api.zarinpal.com/pg/v4/payment/request.json",
		verify:   "https://api.zarinpal.com/pg/v4/payment/verify.json",
		inquiry:  "https://payment.zarinpal.com/pg/v4/payment/inquiry.json",
		reverse:  "https://payment.zarinpal.com/pg/v4/payment/reverse.json",
		startPay: "https://www.zarinpal.com/pg/StartPay/%s",
	},
	Sandbox: {
		request:  "https://sandbox.zarinpal.com/pg/v4/payment/request.json",
		verify:   "https://sandbox.zarinpal.com/pg/v4/payment/verify.json",
		inquiry:  "https://sandbox.zarinpal.com/pg/v4/payment/inquiry.json",
		reverse:  "https://sandbox.zarinpal.com/pg/v4/payment/reverse.json",
		startPay: "https://sandbox.zarinpal.com/pg/StartPay/%s",
	},
	ZarinGate: {
		inquiry:  "https://payment.zarinpal.com/pg/v4/payment/inquiry.json",
		reverse:  "https://payment.zarinpal.com/pg/v4/payment/reverse.json",
		soap:     "https://payment.zarinpal.com/pg/v4/soap/services/WebGate/service",
		startPay: "https://www.zarinpal.com/pg/StartPay/%s/ZarinGate",
	},
}

// Gateway is the gateway of Zarinpal.
type Gateway struct {
	cfg  Config
	http httpx.Client
	urls endpoints
}

// New returns the gateway of Zarinpal.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("zarinpal: the config has no merchant id")
	}
	urls, ok := modes[cfg.Mode]
	if !ok {
		return nil, fmt.Errorf("zarinpal: unknown mode %d", cfg.Mode)
	}
	if cfg.Description == "" {
		cfg.Description = "payment using zarinpal"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}, urls: urls}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Wage is a share of a payment, which Zarinpal pays to an IBAN of its own.
type Wage struct {
	IBAN        string
	Amount      gopay.Money
	Description string
}

// Wages is an option that splits a payment between the merchant and the
// IBANs of the wages. The REST API takes it, not ZarinGate.
type Wages []Wage

// Gateway returns the name of the gateway that takes the option.
func (Wages) Gateway() string { return Name }

type wage struct {
	IBAN        string `json:"iban"`
	Amount      int64  `json:"amount"`
	Description string `json:"description"`
}

type purchaseRequest struct {
	MerchantID  string            `json:"merchant_id"`
	Amount      int64             `json:"amount"`
	Currency    string            `json:"currency"`
	CallbackURL string            `json:"callback_url"`
	Description string            `json:"description"`
	Metadata    map[string]string `json:"metadata"`
	Wages       []wage            `json:"wages,omitempty"`
}

// Purchase registers the payment and sends the payer to the payment page of
// Zarinpal. It takes the Wages option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	var wages []wage
	for _, o := range inv.Options {
		w, ok := o.(Wages)
		if !ok || g.cfg.Mode == ZarinGate {
			return nil, kit.UnsupportedOption(o)
		}
		for _, share := range w {
			rials, err := kit.Rials(share.Amount)
			if err != nil {
				return nil, err
			}
			wages = append(wages, wage{IBAN: share.IBAN, Amount: rials, Description: share.Description})
		}
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	if g.cfg.Mode == ZarinGate {
		tx.ID, err = g.purchaseZarinGate(ctx, inv, callback)
	} else {
		tx.ID, err = g.purchaseREST(ctx, inv, tx.OrderID, callback, wages)
	}
	if err != nil {
		return nil, err
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: fmt.Sprintf(g.urls.startPay, url.PathEscape(tx.ID))},
	}, nil
}

func (g *Gateway) purchaseREST(ctx context.Context, inv gopay.Invoice, orderID, callback string, wages []wage) (string, error) {
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return "", err
	}
	metadata := map[string]string{"order_id": orderID}
	if inv.Payer.Mobile != "" {
		metadata["mobile"] = kit.Mobile(inv.Payer.Mobile)
	}
	if inv.Payer.Email != "" {
		metadata["email"] = inv.Payer.Email
	}
	result, _, err := g.call(ctx, g.urls.request, purchaseRequest{
		MerchantID:  g.cfg.MerchantID,
		Amount:      rials,
		Currency:    "IRR",
		CallbackURL: callback,
		Description: kit.Description(inv, g.cfg.Description),
		Metadata:    metadata,
		Wages:       wages,
	})
	if err != nil {
		return "", err
	}
	switch {
	case result.Code != "100":
		return "", refusal(result.Code.String(), unknownError)
	case result.Authority == "":
		return "", errNoAuthority
	}
	return result.Authority, nil
}

func (g *Gateway) purchaseZarinGate(ctx context.Context, inv gopay.Invoice, callback string) (string, error) {
	tomans, err := kit.Tomans(inv.Amount)
	if err != nil {
		return "", err
	}
	answer, err := soap.Call(ctx, g.http, g.urls.soap, "#PaymentRequest", soap.Request{
		Namespace: "http://zarinpal.com/",
		Operation: "PaymentRequest",
		Qualified: true,
		Params: []soap.Param{
			{Name: "MerchantID", Value: g.cfg.MerchantID},
			{Name: "Amount", Value: strconv.FormatInt(tomans, 10)},
			{Name: "Description", Value: kit.Description(inv, g.cfg.Description)},
			{Name: "Email", Value: inv.Payer.Email},
			{Name: "Mobile", Value: kit.Mobile(inv.Payer.Mobile)},
			{Name: "CallbackURL", Value: callback},
		},
	})
	if err != nil {
		return "", err
	}
	switch {
	case answer.Get("Status") != "100":
		return "", refusal(answer.Get("Status"), unknownError)
	case answer.Get("Authority") == "":
		return "", errNoAuthority
	}
	return answer.Get("Authority"), nil
}

type verifyRequest struct {
	MerchantID string `json:"merchant_id"`
	Authority  string `json:"authority"`
	Amount     int64  `json:"amount"`
}

// Verify confirms the payment. The callback of Zarinpal has the parameters
// Authority and Status; Verify needs neither, but checks those it has.
//
// It fails with gopay.ErrAlreadyVerified for a payment verified before, and
// returns its receipt as well.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if tx.ID == "" {
		return nil, fmt.Errorf("%w: the transaction has no authority", gopay.ErrMissingData)
	}
	if status := params.Get("Status"); status != "" && status != "OK" {
		return nil, &kit.Refusal{Message: translations["-51"], Err: gopay.ErrNotPaid}
	}
	if authority := params.Get("Authority"); authority != "" && authority != tx.ID {
		return nil, &kit.Refusal{Message: "the callback is of another authority", Err: gopay.ErrMismatch}
	}
	if g.cfg.Mode == ZarinGate {
		return g.verifyZarinGate(ctx, tx)
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	result, fields, err := g.call(ctx, g.urls.verify, verifyRequest{
		MerchantID: g.cfg.MerchantID, Authority: tx.ID, Amount: rials,
	})
	if err != nil {
		return nil, err
	}
	code := result.Code.String()
	switch {
	case code != "100" && code != "101":
		return nil, refusal(code, unknownPaymentError)
	case result.RefID == "":
		return nil, errNoReference
	}
	tx.ReferenceID = result.RefID.String()
	receipt := &gopay.Receipt{Transaction: tx, Card: result.CardPan, Details: kit.Details(fields)}
	if code == "101" {
		return receipt, refusal(code, unknownPaymentError)
	}
	return receipt, nil
}

func (g *Gateway) verifyZarinGate(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	answer, err := soap.Call(ctx, g.http, g.urls.soap, "#PaymentVerification", soap.Request{
		Namespace: "http://zarinpal.com/",
		Operation: "PaymentVerification",
		Qualified: true,
		Params: []soap.Param{
			{Name: "MerchantID", Value: g.cfg.MerchantID},
			{Name: "Authority", Value: tx.ID},
			{Name: "Amount", Value: strconv.FormatInt(tomans, 10)},
		},
	})
	if err != nil {
		return nil, err
	}
	status := answer.Get("Status")
	switch {
	case status != "100" && status != "101":
		return nil, refusal(status, unknownPaymentError)
	case answer.Get("RefID") == "":
		return nil, errNoReference
	}
	tx.ReferenceID = answer.Get("RefID")
	receipt := &gopay.Receipt{Transaction: tx, Details: map[string]string{"Status": status, "RefID": tx.ReferenceID}}
	if status == "101" {
		return receipt, refusal(status, unknownPaymentError)
	}
	return receipt, nil
}

type authorityRequest struct {
	MerchantID string `json:"merchant_id"`
	Authority  string `json:"authority"`
}

var statuses = map[string]gopay.Status{
	"VERIFIED": gopay.StatusSettled,
	"PAID":     gopay.StatusPaid,
	"IN_BANK":  gopay.StatusPending,
	"FAILED":   gopay.StatusFailed,
	"REVERSED": gopay.StatusRefunded,
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	result, fields, err := g.callAuthority(ctx, g.urls.inquiry, tx)
	if err != nil {
		return nil, err
	}
	status, ok := statuses[result.Status]
	if !ok {
		status = gopay.StatusUnknown
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: kit.Details(fields)}, nil
}

// Refund reverses the payment: Zarinpal gives the payer back its whole
// amount, within 30 minutes of the payment.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	_, fields, err := g.callAuthority(ctx, g.urls.reverse, tx)
	if err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// callAuthority calls an endpoint that takes the authority of a payment,
// and returns its result if its code is 100.
func (g *Gateway) callAuthority(ctx context.Context, endpoint string, tx gopay.Transaction) (*result, map[string]any, error) {
	if tx.ID == "" {
		return nil, nil, fmt.Errorf("%w: the transaction has no authority", gopay.ErrMissingData)
	}
	result, fields, err := g.call(ctx, endpoint, authorityRequest{MerchantID: g.cfg.MerchantID, Authority: tx.ID})
	if err != nil {
		return nil, nil, err
	}
	if result.Code != "100" {
		return nil, nil, refusal(result.Code.String(), unknownError)
	}
	return result, fields, nil
}

type answer struct {
	Data   json.RawMessage `json:"data"`
	Errors json.RawMessage `json:"errors"`
}

type result struct {
	Code      kit.Text `json:"code"`
	Authority string   `json:"authority"`
	RefID     kit.Text `json:"ref_id"`
	CardPan   string   `json:"card_pan"`
	Status    string   `json:"status"`
}

// call posts to the REST API, and returns the data of the answer: as a
// result, and as fields for the details of receipts. It fails with the
// refusal of the gateway if the answer has errors.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*result, map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
	if err != nil {
		return nil, nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, nil, err
	}
	if code := errorCode(a.Errors); code != "" {
		return nil, nil, refusal(code, unknownError)
	}
	var (
		r      result
		fields map[string]any
	)
	if bytes.HasPrefix(bytes.TrimSpace(a.Data), []byte("{")) {
		decoder := json.NewDecoder(bytes.NewReader(a.Data))
		decoder.UseNumber()
		if err := decoder.Decode(&fields); err != nil {
			return nil, nil, resp.Unexpected(err)
		}
		if err := json.Unmarshal(a.Data, &r); err != nil {
			return nil, nil, resp.Unexpected(err)
		}
	}
	return &r, fields, nil
}

// errorCode returns the code in the errors of an answer: its "code", or else
// the first number in them.
func errorCode(errs json.RawMessage) string {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(errs))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return ""
	}
	if object, ok := value.(map[string]any); ok {
		if code, ok := object["code"].(json.Number); ok {
			return code.String()
		}
	}
	return firstNumber(value)
}

func firstNumber(value any) string {
	switch value := value.(type) {
	case json.Number:
		return value.String()
	case string:
		if _, err := strconv.ParseFloat(value, 64); err == nil {
			return value
		}
	case []any:
		for _, item := range value {
			if n := firstNumber(item); n != "" {
				return n
			}
		}
	case map[string]any:
		for _, item := range value {
			if n := firstNumber(item); n != "" {
				return n
			}
		}
	}
	return ""
}

var (
	errNoAuthority = errors.New("the answer of the gateway has no authority")
	errNoReference = errors.New("the answer of the gateway has no reference id")
)

const (
	unknownError        = "خطای ناشناخته رخ داده است"
	unknownPaymentError = "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"
)

// refusal returns the refusal of the gateway with the code given.
func refusal(code, unknown string) *kit.Refusal {
	message, ok := translations[code]
	if !ok {
		message = unknown
	}
	return &kit.Refusal{Code: code, Message: message, Err: meanings[code]}
}

var meanings = map[string]error{
	"101": gopay.ErrAlreadyVerified,
	"-50": gopay.ErrMismatch,
	"-51": gopay.ErrNotPaid,
}

var translations = map[string]string{
	"100": "تراکنش با موفقیت انجام گردید",
	"101": "عمليات پرداخت موفق بوده و قبلا عملیات وریفای تراكنش انجام شده است",
	"-9":  "خطای اعتبار سنجی - مقادیر ورودی ها را کنترل کنید!",
	"-10": "ای پی و يا مرچنت كد پذيرنده صحيح نمی باشد",
	"-11": "مرچنت کد فعال نیست لطفا با تیم پشتیبانی ما تماس بگیرید",
	"-12": "تلاش بیش از حد در یک بازه زمانی کوتاه",
	"-15": "ترمینال شما به حالت تعلیق در آمده با تیم پشتیبانی تماس بگیرید",
	"-16": "سطح تاييد پذيرنده پايين تر از سطح نقره ای می باشد",
	"-18": "دامنه callback با دامنه ثبت شده یکسان نمی باشد",
	"-30": "اجازه دسترسی به تسویه اشتراکی شناور ندارید",
	"-31": "حساب بانکی تسویه را به پنل اضافه کنید مقادیر وارد شده برای تسهیم صحيح نمی باشد",
	"-32": "مقادیر وارد شده برای تسهیم صحيح نمی باشد",
	"-33": "درصد های وارد شده صحيح نمی باشد",
	"-34": "مبلغ از کل تراکنش بیشتر است",
	"-35": "تعداد افراد دریافت کننده تسهیم بیش از حد مجاز است",
	"-39": "Wages خطا دارد",
	"-40": "پارامترهای اضافی نامعتبر، expire_in معتبر نیست",
	"-50": "مبلغ پرداخت شده با مقدار مبلغ در وریفای متفاوت است",
	"-51": "پرداخت ناموفق",
	"-52": "خطای غیر منتظره با پشتیبانی تماس بگیرید",
	"-53": "اتوریتی برای این مرچنت کد نیست",
	"-54": "اتوریتی نامعتبر است",
	"-60": "امکان ریورس کردن تراکنش با بانک وجود ندارد",
	"-61": "تراکنش موفق نیست یا قبلا ریورس شده است",
	"-62": "آی پی سرور برای درگاه تنظیم نشده است",
	"-63": "حداکثر زمان (30 دقیقه) برای ریورس کردن این تراکنش منقضی شده است",
}
