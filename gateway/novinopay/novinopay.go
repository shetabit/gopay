// Package novinopay is the gateway of Novinopay, https://novinopay.com.
package novinopay

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "novinopay"

const (
	requestURL = "https://api.novinopay.com/payment/ipg/v2/request"
	verifyURL  = "https://api.novinopay.com/payment/ipg/v2/verification"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required, unless in the sandbox
	Sandbox     bool   // pays with the test merchant, unless the config has another
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using novinopay"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Novinopay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Novinopay.
func New(cfg Config) (*Gateway, error) {
	if cfg.Sandbox {
		cfg.MerchantID = cmp.Or(cfg.MerchantID, "test")
	}
	if cfg.MerchantID == "" {
		return nil, errors.New("novinopay: the config has no merchant id")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using novinopay"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call posts to the API, and returns the status and the data of its
// answer. It fails with the refusal of the gateway unless the status is
// 100 or 101.
func (g *Gateway) call(ctx context.Context, url string, body map[string]any) (string, map[string]any, error) {
	body["merchant_id"] = g.cfg.MerchantID
	resp, err := g.http.JSON(ctx, http.MethodPost, url, nil, body)
	if err != nil {
		return "", nil, err
	}
	var a struct {
		Status  kit.Text        `json:"status"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := resp.Decode(&a); err != nil {
		return "", nil, err
	}
	status := a.Status.String()
	if status != "100" && status != "101" {
		return "", nil, &kit.Refusal{Code: status, Message: message(status, a.Message)}
	}
	var data map[string]any
	_ = kit.Decode(a.Data, &data)
	return status, data, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice id of Novinopay is the order id of the transaction, and a card
// of the payer, if it has one, is the only card that may pay.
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
	card, err := kit.Card(inv)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	body := map[string]any{
		"amount":       rials,
		"callback_url": callback,
		"invoice_id":   tx.OrderID,
		"description":  kit.Description(inv, g.cfg.Description),
	}
	for name, value := range map[string]string{
		"mobile": kit.Mobile(inv.Payer.Mobile), "email": inv.Payer.Email, "name": inv.Payer.Name, "card_pan": card,
	} {
		if value != "" {
			body[name] = value
		}
	}
	_, data, err := g.call(ctx, requestURL, body)
	if err != nil {
		return nil, err
	}
	details := kit.Details(data)
	if tx.ID = details["authority"]; tx.ID == "" || details["payment_url"] == "" {
		return nil, errors.New("درگاه بدون شناسه تراکنش و آدرس پرداخت پاسخ داد")
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: details["payment_url"]}}, nil
}

// Verify confirms the payment. The callback has the parameters
// PaymentStatus and Authority. A payment verified before fails with
// gopay.ErrAlreadyVerified, along with its receipt when Novinopay tells
// its reference.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if status := params.Get("PaymentStatus"); status != "" && status != "OK" {
		return nil, &kit.Refusal{Message: "پرداخت ناموفق بوده و یا توسط کاربر لغو شده است.", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "Authority", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	status, data, err := g.call(ctx, verifyURL, map[string]any{"amount": rials, "authority": tx.ID})
	if err != nil {
		var refusal *kit.Refusal
		if errors.As(err, &refusal) {
			refusal.Err = sentinels[refusal.Code]
		}
		return nil, err
	}
	details := kit.Details(data)
	var verifiedBefore error
	if status == "101" {
		verifiedBefore = &kit.Refusal{Code: status, Message: message(status, ""), Err: gopay.ErrAlreadyVerified}
	}
	if tx.ReferenceID = details["ref_id"]; tx.ReferenceID == "" {
		if verifiedBefore != nil {
			return nil, verifiedBefore
		}
		return nil, errors.New("درگاه بدون شماره پیگیری تراکنش پاسخ داد")
	}
	return &gopay.Receipt{Transaction: tx, Card: details["card_pan"], Details: details}, verifiedBefore
}

// sentinels are the errors of the codes of verifications.
var sentinels = map[string]error{
	"-110": gopay.ErrMismatch,
	"-111": gopay.ErrPending,
	"-112": gopay.ErrNotPaid,
	"-113": gopay.ErrNotPaid,
	"-114": gopay.ErrNotPaid,
	"-115": gopay.ErrNotPaid,
	"-116": gopay.ErrNotPaid,
}

// message returns the message of the status, else the message of the
// gateway.
func message(status, fallback string) string {
	if m, ok := messages[status]; ok {
		return m
	}
	return cmp.Or(fallback, "خطای ناشناخته‌ای رخ داده است.")
}

var messages = map[string]string{
	"101":  "عملیات پرداخت موفق بوده و قبلا تاییدیه تراکنش انجام شده است.",
	"-1":   "درخواست بر اساس اعتبارسنجی اولیه رد شد.",
	"-101": "کد پذیرنده وارد شده نامعتبر یا غیرفعال است.",
	"-102": "آی‌پی سرور درخواست دهنده معتبر نمی‌باشد.",
	"-103": "آدرس بازگشتی با آدرس درگاه پرداخت ثبت شده همخوانی ندارد.",
	"-104": "مبلغ ارسال شده صحیح نمی‌باشد.",
	"-105": "مجموع مبلغ تراکنش و کارمزد نباید بیش از 1,000,000,000 ریال باشد.",
	"-106": "شماره کارت ارسالی معتبر نمی‌باشد.",
	"-107": "وب‌سرویس مقصد جهت اتصال معتبر نمی‌باشد.",
	"-108": "ایجاد تراکنش با خطای سیستمی مواجه شد.",
	"-109": "مقدار authority معتبر نبوده و یا با کد پذیرنده مطابقت ندارد.",
	"-110": "مبلغ ارسال شده برای تاییدیه با مبلغ تراکنش یکسان نیست.",
	"-111": "تراکنش در انتظار پرداخت می‌باشد.",
	"-112": "تراکنش ناموفق بوده و امکان تایید آن وجود ندارد.",
	"-113": "مدت زمان تایید تراکنش به اتمام رسیده و مبلغ به حساب پرداخت کننده برگشت خواهد خورد.",
	"-114": "تراکنش به حساب پرداخت کننده مرجوع شده است.",
	"-115": "سشن ایجاد شده جهت پرداخت منقضی شده است.",
	"-116": "وریفای تراکنش از سمت بانک رد شد.",
	"-117": "ارسال شماره کارت جهت پرداخت الزامی می‌باشد.",
}
