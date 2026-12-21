// Package irandargah is the gateway of IranDargah, https://irandargah.com.
package irandargah

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "irandargah"

// Config configures the gateway.
type Config struct {
	MerchantID  string // required, unless Sandbox is set
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one
	Sandbox     bool   // use the sandbox of the gateway, with its test merchant id if MerchantID is empty
	HTTPClient  *http.Client
}

// Gateway is the gateway of IranDargah.
type Gateway struct {
	cfg  Config
	base string
	http httpx.Client
}

// New returns the gateway of IranDargah.
func New(cfg Config) (*Gateway, error) {
	base := "https://dargaah.com"
	if cfg.Sandbox {
		base += "/sandbox"
		if cfg.MerchantID == "" {
			cfg.MerchantID = "TEST"
		}
	}
	if cfg.MerchantID == "" {
		return nil, errors.New("irandargah: the config has no merchant id")
	}
	return &Gateway{cfg: cfg, base: base, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type answer struct {
	Status     kit.Text `json:"status"`
	Authority  string   `json:"authority"`
	RefID      kit.Text `json:"refId"`
	CardNumber string   `json:"cardNumber"`
}

// Purchase registers the payment and sends the payer to the gateway.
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
	form := url.Values{
		"merchantID":  {g.cfg.MerchantID},
		"amount":      {strconv.FormatInt(rials, 10)},
		"callbackURL": {callback},
		"orderId":     {tx.OrderID},
	}
	for name, value := range map[string]string{
		"cardNumber":  card,
		"mobile":      kit.Mobile(inv.Payer.Mobile),
		"description": kit.Description(inv, g.cfg.Description),
	} {
		if value != "" {
			form.Set(name, value)
		}
	}
	resp, err := g.http.Form(ctx, http.MethodPost, g.base+"/payment", nil, form)
	if err != nil {
		return nil, err
	}
	var a answer
	switch err := resp.Decode(&a); {
	case err != nil:
		return nil, err
	case a.Status != "200":
		return nil, refusal(a.Status.String())
	case a.Authority == "":
		return nil, errors.New("the answer of the gateway has no authority")
	}
	tx.ID = a.Authority
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: g.base + "/ird/startpay/" + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	MerchantID string `json:"merchantID"`
	Authority  string `json:"authority"`
	Amount     int64  `json:"amount"`
	OrderID    string `json:"orderId"`
}

// Verify confirms the payment. The callback has the parameters code,
// authority and orderId.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if code := params.Get("code"); code != "100" {
		r := refusal(code)
		r.Err = gopay.ErrNotPaid
		return nil, r
	}
	if err := kit.SameID(params, "authority", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.base+"/verification", nil,
		verifyRequest{MerchantID: g.cfg.MerchantID, Authority: tx.ID, Amount: rials, OrderID: tx.OrderID})
	if err != nil {
		return nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	switch err := resp.Decode(&a); {
	case err != nil:
		return nil, err
	case a.Status != "100" && a.Status != "101":
		return nil, refusal(a.Status.String())
	case a.RefID == "":
		return nil, errors.New("the answer of the gateway has no reference id")
	}
	tx.ReferenceID = a.RefID.String()
	receipt := &gopay.Receipt{Transaction: tx, Card: a.CardNumber, Details: kit.Details(fields)}
	if a.Status == "101" {
		return receipt, refusal("101")
	}
	return receipt, nil
}

func refusal(code string) *kit.Refusal {
	message, ok := translations[code]
	if !ok {
		message = "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"
	}
	return &kit.Refusal{Code: code, Message: message, Err: meanings[code]}
}

var meanings = map[string]error{
	"101": gopay.ErrAlreadyVerified,
	"-1":  gopay.ErrNotPaid,
	"-11": gopay.ErrMismatch,
	"-12": gopay.ErrNotPaid,
	"-30": gopay.ErrNotPaid,
}

var translations = map[string]string{
	"100": "تراکنش با موفقیت انجام ‌شده‌ است",
	"101": "تراکنش قبلا وریفای شده است",
	"200": "اتصال به درگاه بانک با موفقیت انجام ‌شده است",
	"201": "در حال پرداخت در درگاه بانک",
	"403": "کد مرچنت صحیح نمی‌باشد",
	"404": "تراکنش یافت نشد",
	"-1":  "کاربر از انجام تراکنش منصرف‌ شده است",
	"-2":  "اطلاعات ارسالی صحیح نمی‌باشد",
	"-10": "مبلغ تراکنش کمتر از ۱۰،۰۰۰ ریال است",
	"-11": "مبلغ تراکنش با مبلغ پرداخت، یکسان نیست. مبلغ برگشت خورد",
	"-12": "شماره کارتی که با آن، تراکنش انجام ‌شده است با شماره کارت ارسالی، مغایرت دارد. مبلغ برگشت خورد",
	"-13": "تراکنش تکراری است",
	"-20": "شناسه تراکنش یافت‌ نشد",
	"-21": "مدت زمان مجاز، جهت ارسال به بانک گذشته‌است",
	"-22": "تراکنش برای بانک ارسال شده است",
	"-23": "خطا در اتصال به درگاه بانک",
	"-30": "اشکالی در فرایند پرداخت ایجاد ‌شده است. مبلغ برگشت خورد",
	"-31": "خطای ناشناخته",
}
