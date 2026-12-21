// Package paystar is the gateway of Paystar, https://paystar.ir.
package paystar

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "paystar"

const (
	createURL = "https://core.paystar.ir/api/pardakht/create/"
	verifyURL = "https://core.paystar.ir/api/pardakht/verify/"
	payURL    = "https://core.paystar.ir/api/pardakht/payment/"
)

// Config configures the gateway.
type Config struct {
	GatewayID   string // required
	SignKey     string // required: the key that signs the requests
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using paystar"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Paystar.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Paystar.
func New(cfg Config) (*Gateway, error) {
	if cfg.GatewayID == "" || cfg.SignKey == "" {
		return nil, errors.New("paystar: the config needs a gateway id and a sign key")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using paystar"
	}
	return &Gateway{
		cfg:    cfg,
		header: http.Header{"Authorization": {"Bearer " + cfg.GatewayID}},
		http:   httpx.Client{HTTP: cfg.HTTPClient},
	}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// sign returns the signature of the parts.
func (g *Gateway) sign(parts ...string) string {
	mac := hmac.New(sha512.New, []byte(g.cfg.SignKey))
	for i, part := range parts {
		if i > 0 {
			mac.Write([]byte("#"))
		}
		mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil))
}

type createRequest struct {
	Amount      int64  `json:"amount"`
	OrderID     string `json:"order_id"`
	Mail        string `json:"mail,omitempty"`
	Phone       string `json:"phone,omitempty"`
	Description string `json:"description"`
	Callback    string `json:"callback"`
	Sign        string `json:"sign"`
}

type verifyRequest struct {
	Amount       int64  `json:"amount"`
	RefNum       string `json:"ref_num"`
	TrackingCode string `json:"tracking_code"`
	Sign         string `json:"sign"`
}

type answer struct {
	Status kit.Text `json:"status"`
	Data   struct {
		RefNum kit.Text `json:"ref_num"`
		Token  string   `json:"token"`
	} `json:"data"`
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
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	amount := strconv.FormatInt(rials, 10)
	a, _, err := g.call(ctx, createURL, createRequest{
		Amount:      rials,
		OrderID:     tx.OrderID,
		Mail:        inv.Payer.Email,
		Phone:       kit.Mobile(inv.Payer.Mobile),
		Description: kit.Description(inv, g.cfg.Description),
		Callback:    callback,
		Sign:        g.sign(amount, tx.OrderID, callback),
	})
	if err != nil {
		return nil, err
	}
	if a.Data.RefNum == "" || a.Data.Token == "" {
		return nil, errors.New("the answer of the gateway has no ref_num or token")
	}
	tx.ID = a.Data.RefNum.String()
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"token": a.Data.Token}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters status,
// ref_num, card_number and tracking_code, which a paid payment has.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	tracking, card := params.Get("tracking_code"), params.Get("card_number")
	if tracking == "" {
		r := refusal(params.Get("status"))
		r.Err = gopay.ErrNotPaid
		return nil, r
	}
	if err := kit.SameID(params, "ref_num", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = tracking
	receipt := &gopay.Receipt{Transaction: tx, Card: card, Details: map[string]string{"ref_num": tx.ID, "tracking_code": tracking}}
	_, fields, err := g.call(ctx, verifyURL, verifyRequest{
		Amount:       rials,
		RefNum:       tx.ID,
		TrackingCode: tracking,
		Sign:         g.sign(strconv.FormatInt(rials, 10), tx.ID, card, tracking),
	})
	if errors.Is(err, gopay.ErrAlreadyVerified) {
		return receipt, err
	}
	if err != nil {
		return nil, err
	}
	for name, value := range kit.Details(fields) {
		receipt.Details[name] = value
	}
	return receipt, nil
}

// call posts to the gateway, and fails with its refusal unless the status of
// its answer is 1. It returns the data of the answer as fields too.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*answer, map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, g.header, body)
	if err != nil {
		return nil, nil, err
	}
	var (
		a      answer
		fields struct {
			Data map[string]any `json:"data"`
		}
	)
	if err := resp.Decode(&a); err != nil {
		return nil, nil, err
	}
	if a.Status != "1" {
		return nil, nil, refusal(a.Status.String())
	}
	// The data of some answers is no object.
	_ = resp.Decode(&fields)
	return &a, fields.Data, nil
}

func refusal(code string) *kit.Refusal {
	message, ok := translations[code]
	if !ok {
		message = "خطای ناشناخته رخ داده است."
	}
	return &kit.Refusal{Code: code, Message: message, Err: meanings[code]}
}

var meanings = map[string]error{
	"-6":  gopay.ErrAlreadyVerified,
	"-9":  gopay.ErrNotPaid,
	"-98": gopay.ErrNotPaid,
}

var translations = map[string]string{
	"1":   "موفق",
	"-1":  "درخواست نامعتبر (خطا در پارامترهای ورودی)",
	"-2":  "درگاه فعال نیست",
	"-3":  "توکن تکراری است",
	"-4":  "مبلغ بیشتر از سقف مجاز درگاه است",
	"-5":  "شناسه ref_num معتبر نیست",
	"-6":  "تراکنش قبلا وریفای شده است",
	"-7":  "پارامترهای ارسال شده نامعتبر است",
	"-8":  "تراکنش را نمیتوان وریفای کرد",
	"-9":  "تراکنش وریفای نشد",
	"-98": "تراکنش ناموفق",
	"-99": "خطای سامانه",
}
