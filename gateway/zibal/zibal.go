// Package zibal is the gateway of Zibal, https://zibal.ir.
package zibal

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
const Name = "zibal"

const (
	requestURL = "https://gateway.zibal.ir/v1/request"
	verifyURL  = "https://gateway.zibal.ir/v1/verify"
	inquiryURL = "https://gateway.zibal.ir/v1/inquiry"
	startURL   = "https://gateway.zibal.ir/start/"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required, unless Sandbox is set
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using zibal"
	Direct      bool   // send the payer to the bank right away, past the page of Zibal
	Referer     string // the Referer header of the requests, if Zibal asks for one
	Sandbox     bool   // use the test merchant of Zibal if MerchantID is empty
	HTTPClient  *http.Client
}

// Gateway is the gateway of Zibal.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Zibal.
func New(cfg Config) (*Gateway, error) {
	if cfg.Sandbox && cfg.MerchantID == "" {
		cfg.MerchantID = "zibal"
	}
	if cfg.MerchantID == "" {
		return nil, errors.New("zibal: the config has no merchant id")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using zibal"
	}
	g := &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}
	if cfg.Referer != "" {
		g.header = http.Header{"Referer": {cfg.Referer}}
	}
	return g, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type request struct {
	Merchant     string   `json:"merchant"`
	Amount       int64    `json:"amount"`
	CallbackURL  string   `json:"callbackUrl"`
	Description  string   `json:"description"`
	Mobile       string   `json:"mobile,omitempty"`
	OrderID      string   `json:"orderId"`
	NationalCode string   `json:"nationalCode,omitempty"`
	AllowedCards []string `json:"allowedCards,omitempty"`
}

type answer struct {
	Result     kit.Text `json:"result"`
	Message    string   `json:"message"`
	TrackID    kit.Text `json:"trackId"`
	RefNumber  kit.Text `json:"refNumber"`
	CardNumber string   `json:"cardNumber"`
	Amount     kit.Text `json:"amount"`
	Status     kit.Text `json:"status"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// payer can pay with any of the cards of the payer, if it has some.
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
	a, _, err := g.call(ctx, requestURL, request{
		Merchant:     g.cfg.MerchantID,
		Amount:       rials,
		CallbackURL:  callback,
		Description:  kit.Description(inv, g.cfg.Description),
		Mobile:       kit.Mobile(inv.Payer.Mobile),
		OrderID:      tx.OrderID,
		NationalCode: inv.Payer.NationalCode,
		AllowedCards: inv.Payer.Cards,
	})
	if err != nil {
		return nil, err
	}
	if tx.ID = a.TrackID.String(); tx.ID == "" {
		return nil, errors.New("the answer of the gateway has no track id")
	}
	pay := startURL + url.PathEscape(tx.ID)
	if g.cfg.Direct {
		pay += "/direct"
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: pay}}, nil
}

type track struct {
	Merchant string `json:"merchant"`
	TrackID  int64  `json:"trackId"`
}

func (g *Gateway) track(tx gopay.Transaction) (track, error) {
	id, err := strconv.ParseInt(tx.ID, 10, 64)
	if err != nil {
		return track{}, &kit.Refusal{Message: "the transaction has no track id of Zibal", Err: gopay.ErrMissingData}
	}
	return track{Merchant: g.cfg.MerchantID, TrackID: id}, nil
}

// Verify confirms the payment. The callback has the parameters success,
// trackId and status.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if success := params.Get("success"); success != "" && success != "1" {
		status := params.Get("status")
		return nil, &kit.Refusal{Code: status, Message: message(status), Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "trackId", tx.ID); err != nil {
		return nil, err
	}
	body, err := g.track(tx)
	if err != nil {
		return nil, err
	}
	a, fields, err := g.call(ctx, verifyURL, body)
	var refusal *kit.Refusal
	switch {
	case errors.As(err, &refusal) && refusal.Code == "201":
		refusal.Err = gopay.ErrAlreadyVerified
		if a == nil || a.RefNumber == "" {
			return nil, err
		}
	case errors.As(err, &refusal) && refusal.Code == "202":
		refusal.Err = gopay.ErrNotPaid
		return nil, err
	case err != nil:
		return nil, err
	}
	if a.Amount != "" {
		if rials, _ := kit.Rials(tx.Amount); a.Amount.String() != strconv.FormatInt(rials, 10) {
			return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
		}
	}
	tx.ReferenceID = a.RefNumber.String()
	return &gopay.Receipt{Transaction: tx, Card: a.CardNumber, Details: kit.Details(fields)}, err
}

var statuses = map[string]gopay.Status{
	"-1": gopay.StatusPending,
	"1":  gopay.StatusSettled,
	"2":  gopay.StatusPaid,
	"15": gopay.StatusRefunded,
	"16": gopay.StatusRefunded,
	"18": gopay.StatusRefunded,
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	body, err := g.track(tx)
	if err != nil {
		return nil, err
	}
	a, fields, err := g.call(ctx, inquiryURL, body)
	if err != nil {
		return nil, err
	}
	status, ok := statuses[a.Status.String()]
	if n, _ := strconv.Atoi(a.Status.String()); !ok && n >= 3 && n <= 12 {
		status, ok = gopay.StatusFailed, true
	}
	if !ok {
		status = gopay.StatusUnknown
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: kit.Details(fields)}, nil
}

// call posts to the gateway, and fails with its refusal unless the result
// of its answer is 100. It returns the answer along with a refusal.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*answer, map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, g.header, body)
	if err != nil {
		return nil, nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, nil, err
	}
	if !resp.OK() {
		code := strconv.Itoa(resp.Status)
		if a.Message == "" {
			a.Message = "خطا در ارتباط با درگاه رخ داده است."
		}
		return nil, nil, &kit.Refusal{Code: code, Message: a.Message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	if a.Result != "100" {
		return &a, fields, &kit.Refusal{Code: a.Result.String(), Message: message(a.Result.String())}
	}
	return &a, fields, nil
}

func message(code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

var messages = map[string]string{
	"-2":  "خطای داخلی",
	"-1":  "در انتظار پردخت",
	"2":   "پرداخت شده - تاییدنشده",
	"3":   "تراکنش توسط کاربر لغو شد.",
	"4":   "شماره کارت نامعتبر می‌باشد.",
	"5":   "موجودی حساب کافی نمی‌باشد.",
	"6":   "رمز واردشده اشتباه می‌باشد.",
	"7":   "تعداد درخواست‌ها بیش از حد مجاز می‌باشد.",
	"8":   "تعداد پرداخت اینترنتی روزانه بیش از حد مجاز می‌باشد.",
	"9":   "مبلغ پرداخت اینترنتی روزانه بیش از حد مجاز می‌باشد.",
	"10":  "صادرکننده‌ی کارت نامعتبر می‌باشد.",
	"11":  "‌خطای سوییچ",
	"12":  "کارت قابل دسترسی نمی‌باشد.",
	"15":  "تراکنش استرداد شده",
	"16":  "تراکنش در حال استرداد",
	"18":  "تراکنش ریورس شده",
	"102": "merchantیافت نشد.",
	"103": "merchantغیرفعال",
	"104": "merchantنامعتبر",
	"105": "amountبایستی بزرگتر از 1,000 ریال باشد.",
	"106": "callbackUrlنامعتبر می‌باشد. (شروع با http و یا https)",
	"113": "amountمبلغ تراکنش از سقف میزان تراکنش بیشتر است.",
	"114": "کدملی ارسالی نامعتبر است.",
	"201": "قبلا تایید شده",
	"202": "سفارش پرداخت نشده یا ناموفق بوده است.",
	"203": "trackId نامعتبر می‌باشد.",
}
