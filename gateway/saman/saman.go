// Package saman is the gateway of Saman, https://sep.ir, through its SOAP
// services. New merchants of Saman use the REST API of the sep package.
package saman

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/soap"
)

// Name is the name of the gateway.
const Name = "saman"

const (
	initURL      = "https://sep.shaparak.ir/Payments/InitPayment.asmx"
	payURL       = "https://sep.shaparak.ir/payment.aspx"
	referenceURL = "https://sep.shaparak.ir/payments/referencepayment.asmx"
	namespace    = "urn:Foo"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required
	Password    string // the password of the merchant, which the refunds need
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Saman.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Saman.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("saman: the config has no merchant id")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

func text(name, value string) soap.Param {
	return soap.Param{Name: name, Value: value, Type: "xsd:string"}
}

// call calls the operation and returns its result.
func (g *Gateway) call(ctx context.Context, endpoint, operation string, params ...soap.Param) (string, error) {
	answer, err := soap.Call(ctx, g.http, endpoint, "", soap.Request{
		Namespace: namespace, Operation: operation, Encoded: true, Params: params,
	})
	if err != nil {
		return "", err
	}
	return cmp.Or(answer.Get("result"), answer.Get("return"), answer.Get(operation+"Result")), nil
}

// Purchase registers the payment and sends the payer to the gateway. The id
// of the transaction is its reservation number, ResNum, which is its order
// id.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	tx.ID = tx.OrderID
	token, err := g.call(ctx, initURL, "RequestToken",
		text("TermID", g.cfg.MerchantID),
		text("ResNum", tx.ID),
		soap.Param{Name: "TotalAmount", Value: strconv.FormatInt(rials, 10), Type: "xsd:long"},
	)
	if err != nil {
		return nil, err
	}
	if code, err := strconv.Atoi(token); token == "" || err == nil && code < 0 {
		return nil, &kit.Refusal{Code: token, Message: message(purchaseMessages, token)}
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"Token": token, "RedirectUrl": callback}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters State,
// ResNum and RefNum. If the payer paid another amount, Verify reverses the
// payment, when the config has the password, and fails with
// gopay.ErrMismatch.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if state := params.Get("State"); state != "" && state != "OK" {
		return nil, &kit.Refusal{Code: state, Message: "پرداخت انجام نشد.", Err: gopay.ErrNotPaid}
	}
	if tx.ID == "" || params.Get("ResNum") != tx.ID {
		return nil, &kit.Refusal{Code: "-101", Message: message(verifyMessages, "-101"), Err: gopay.ErrMismatch}
	}
	refNum := params.Get("RefNum")
	if refNum == "" {
		return nil, fmt.Errorf("%w: the callback has no RefNum", gopay.ErrMissingData)
	}
	result, err := g.call(ctx, referenceURL, "verifyTransaction", text("String_1", refNum), text("String_2", g.cfg.MerchantID))
	if err != nil {
		return nil, err
	}
	verified, err := strconv.ParseFloat(result, 64)
	switch {
	case err != nil:
		return nil, fmt.Errorf("the gateway answered %q, which is no amount", result)
	case verified < 0:
		code := strconv.FormatFloat(verified, 'f', -1, 64)
		refusal := &kit.Refusal{Code: code, Message: message(verifyMessages, code)}
		if code == "-6" {
			refusal.Err = gopay.ErrNotPaid
		}
		return nil, refusal
	}
	tx.ReferenceID = refNum
	if rials, _ := kit.Rials(tx.Amount); verified != float64(rials) {
		refusal := &kit.Refusal{Code: "-100", Message: message(verifyMessages, "-100"), Err: gopay.ErrMismatch}
		if g.cfg.Password != "" {
			if err := g.reverse(ctx, tx, int64(verified)); err != nil {
				refusal.Message += " The reversal failed: " + err.Error()
			}
		}
		return nil, refusal
	}
	details := kit.Params(params, "State", "StateCode", "ResNum", "RefNum", "CID", "TraceNo", "RRN", "SecurePan")
	return &gopay.Receipt{Transaction: tx, Card: params.Get("SecurePan"), Details: details}, nil
}

// Refund reverses the verified payment, which needs its ReferenceID and the
// password of the merchant: Saman gives the payer back its whole amount.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.RefundPartially(ctx, tx, tx.Amount)
}

// RefundPartially reverses a part of the amount of the verified payment,
// which needs its ReferenceID and the password of the merchant.
func (g *Gateway) RefundPartially(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx, amount)
	return receipt, kit.Wrap(Name, gopay.OpRefundPartially, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	if amount.Currency != tx.Amount.Currency || amount.Value <= 0 || amount.Value > tx.Amount.Value {
		return nil, fmt.Errorf("%w: a refund of %v of a payment of %v", gopay.ErrInvalidAmount, amount, tx.Amount)
	}
	rials, err := kit.Rials(amount)
	if err != nil {
		return nil, err
	}
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the transaction has no RefNum", gopay.ErrMissingData)
	}
	if g.cfg.Password == "" {
		return nil, errors.New("the config has no password, which the refunds need")
	}
	if err := g.reverse(ctx, tx, rials); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx}, nil
}

// reverse gives the payer back the amount of rials of the payment.
func (g *Gateway) reverse(ctx context.Context, tx gopay.Transaction, rials int64) error {
	result, err := g.call(ctx, referenceURL, "reverseTransaction1",
		text("String_1", tx.ReferenceID),
		text("String_2", g.cfg.MerchantID),
		text("String_3", g.cfg.Password),
		soap.Param{Name: "Double_4", Value: strconv.FormatInt(rials, 10), Type: "xsd:double"},
	)
	if err != nil {
		return err
	}
	if code := strings.TrimSuffix(result, ".0"); code != "1" {
		return &kit.Refusal{Code: code, Message: message(verifyMessages, code)}
	}
	return nil
}

func message(messages map[string]string, code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

// purchaseMessages are the messages of the errors of the token requests.
var purchaseMessages = map[string]string{
	"-1":  " تراکنش توسط خریدار کنسل شده است.",
	"-6":  "سند قابل برگشت کامل یافته است. یا خارج از زمان 30 دقیقه ارسال شده است.",
	"-18": "IP Address فروشنده نا‌معتبر است.",
	"79":  "مبلغ سند برگشتی، از مبلغ تراکنش اصلی بیشتر است.",
	"12":  "درخواست برگشت یک تراکنش رسیده است، در حالی که تراکنش اصلی پیدا نمی شود.",
	"14":  "شماره کارت نامعتبر است.",
	"15":  "چنین صادر کننده کارتی وجود ندارد.",
	"33":  "از تاریخ انقضای کارت گذشته است و کارت دیگر معتبر نیست.",
	"38":  "رمز کارت 3 مرتبه اشتباه وارد شده است در نتیجه کارت غیر فعال خواهد شد.",
	"55":  "خریدار رمز کارت را اشتباه وارد کرده است.",
	"61":  "مبلغ بیش از سقف برداشت می باشد.",
	"93":  "تراکنش Authorize شده است (شماره PIN و PAN درست هستند) ولی امکان سند خوردن وجود ندارد.",
	"68":  "تراکنش در شبکه بانکی Timeout خورده است.",
	"34":  "خریدار یا فیلد CVV2 و یا فیلد ExpDate را اشتباه وارد کرده است (یا اصلا وارد نکرده است).",
	"51":  "موجودی حساب خریدار، کافی نیست.",
	"84":  "سیستم بانک صادر کننده کارت خریدار، در وضعیت عملیاتی نیست.",
	"96":  "کلیه خطاهای دیگر بانکی باعث ایجاد چنین خطایی می گردد.",
}

// verifyMessages are the messages of the errors of the verifications and
// the reversals.
var verifyMessages = map[string]string{
	"-1":   "خطا در پردازش اطلاعات ارسالی (مشکل در یکی از ورودی ها و ناموفق بودن فراخوانی متد برگشت تراکنش)",
	"-3":   "ورودی ها حاوی کارکترهای غیرمجاز میباشند.",
	"-4":   "کلمه عبور یا کد فروشنده اشتباه است (Merchant Authentication Failed)",
	"-6":   "سند قابل برگشت کامل یافته است. یا خارج از زمان 30 دقیقه ارسال شده است.",
	"-7":   "رسید دیجیتالی تهی است.",
	"-8":   "طول ورودی ها بیشتر از حد مجاز است.",
	"-9":   "وجود کارکترهای غیرمجاز در مبلغ برگشتی.",
	"-10":  "رسید دیجیتالی به صورت Base64 نیست (حاوی کاراکترهای غیرمجاز است)",
	"-11":  "طول ورودی ها کمتر از حد مجاز است.",
	"-12":  "مبلغ برگشتی منفی است.",
	"-13":  "مبلغ برگشتی برای برگشت جزئی بیش از مبلغ برگشت نخورده ی رسید دیجیتالی است.",
	"-14":  "چنین تراکنشی تعریف نشده است.",
	"-15":  "مبلغ برگشتی به صورت اعشاری داده شده است.",
	"-16":  "خطای داخلی سیستم",
	"-17":  "برگشت زدن جزیی تراکنش مجاز نمی باشد.",
	"-18":  "IP Address فروشنده نا معتبر است و یا رمز تابع بازگشتی (reverseTransaction) اشتباه است.",
	"-100": "مبلغ برگشتی با مبلغ فاکتور همخوانی ندارد.",
	"-101": "اطلاعات پرداخت با فاکتور همخوانی ندارد.",
}
