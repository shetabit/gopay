// Package aqayepardakht is the gateway of Aqayepardakht,
// https://aqayepardakht.ir.
//
// It takes payments in whole tomans.
package aqayepardakht

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "aqayepardakht"

const (
	createURL = "https://panel.aqayepardakht.ir/api/v2/create"
	verifyURL = "https://panel.aqayepardakht.ir/api/v2/verify"
	payURL    = "https://panel.aqayepardakht.ir/startpay/"
)

// Config configures the gateway.
type Config struct {
	Pin         string // required, unless Sandbox is set
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one
	Sandbox     bool   // use the sandbox of the gateway, which needs no pin
	HTTPClient  *http.Client
}

// Gateway is the gateway of Aqayepardakht.
type Gateway struct {
	cfg    Config
	payURL string
	http   httpx.Client
}

// New returns the gateway of Aqayepardakht.
func New(cfg Config) (*Gateway, error) {
	pay := payURL
	if cfg.Sandbox {
		cfg.Pin = "sandbox"
		pay += "sandbox/"
	}
	if cfg.Pin == "" {
		return nil, errors.New("aqayepardakht: the config has no pin")
	}
	return &Gateway{cfg: cfg, payURL: pay, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type createRequest struct {
	Pin         string `json:"pin"`
	Amount      int64  `json:"amount"`
	Callback    string `json:"callback"`
	InvoiceID   string `json:"invoice_id"`
	Mobile      string `json:"mobile,omitempty"`
	Email       string `json:"email,omitempty"`
	CardNumber  string `json:"card_number,omitempty"`
	Description string `json:"description,omitempty"`
}

type answer struct {
	Status  string   `json:"status"`
	Code    kit.Text `json:"code"`
	TransID string   `json:"transid"`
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
	tomans, err := kit.Tomans(inv.Amount)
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
	var a answer
	if err := g.call(ctx, createURL, createRequest{
		Pin:         g.cfg.Pin,
		Amount:      tomans,
		Callback:    callback,
		InvoiceID:   tx.OrderID,
		Mobile:      kit.Mobile(inv.Payer.Mobile),
		Email:       inv.Payer.Email,
		CardNumber:  card,
		Description: kit.Description(inv, g.cfg.Description),
	}, &a); err != nil {
		return nil, err
	}
	if a.TransID == "" {
		return nil, errors.New("the answer of the gateway has no transid")
	}
	tx.ID = a.TransID
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: g.payURL + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	Pin     string `json:"pin"`
	Amount  int64  `json:"amount"`
	TransID string `json:"transid"`
}

// Verify confirms the payment. The callback has the parameters transid and
// tracking_number, which a paid payment has.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	tracking := params.Get("tracking_number")
	if tracking == "" {
		return nil, &kit.Refusal{Message: "پرداخت ناموفق.", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "transid", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = tracking
	receipt := &gopay.Receipt{Transaction: tx}
	var a answer
	err = g.call(ctx, verifyURL, verifyRequest{Pin: g.cfg.Pin, Amount: tomans, TransID: tx.ID}, &a)
	if errors.Is(err, gopay.ErrAlreadyVerified) {
		return receipt, err
	}
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

// call posts to the gateway, and fails with its refusal unless its answer
// is a success.
func (g *Gateway) call(ctx context.Context, endpoint string, body any, a *answer) error {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
	if err != nil {
		return err
	}
	if err := resp.Decode(a); err != nil {
		return err
	}
	if a.Status != "success" {
		return refusal(a.Code.String())
	}
	return nil
}

func refusal(code string) *kit.Refusal {
	message, ok := translations[code]
	if !ok {
		message = "خطای نامشخص."
	}
	return &kit.Refusal{Code: code, Message: message, Err: meanings[code]}
}

var meanings = map[string]error{
	"0":   gopay.ErrNotPaid,
	"2":   gopay.ErrAlreadyVerified,
	"-10": gopay.ErrMismatch,
}

var translations = map[string]string{
	"-1":  "مبلغ نباید خالی باشد.",
	"-2":  "کد پین درگاه نمیتواند خالی باشد.",
	"-3":  "آدرس بازگشت نمیتواند خالی باشد.",
	"-4":  "مبلغ وارد شده اشتباه است.",
	"-5":  "مبلع باید بین 100 تومان تا 50 میلیون تومان باشد.",
	"-6":  "کد پین وارد شده اشتباه است.",
	"-7":  "کد تراکنش نمیتواند خالی باشد.",
	"-8":  "تراکنش مورد نظر وجود ندارد.",
	"-9":  "کد پین درگاه با درگاه تراکنش مطابقت ندارد.",
	"-10": "مبلغ با مبلغ تراکنش مطابقت ندارد.",
	"-11": "درگاه در انتظار تایید و یا غیرفعال است.",
	"-12": "امکان ارسال درخواست برای این پذیرنده وجود ندارد.",
	"-13": "شماره کارت باید 16 رقم چسبیده بهم باشد.",
	"0":   "پرداخت انجام نشد.",
	"1":   "پرداخت با موفقیت انجام شد.",
	"2":   "تراکنش قبلا وریفای شده است.",
}
