// Package payfa is the gateway of Payfa, https://payfa.com.
package payfa

import (
	"cmp"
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
const Name = "payfa"

const (
	requestURL = "https://payment.payfa.com/v2/api/Transaction/Request"
	verifyURL  = "https://payment.payfa.com/v2/api/Transaction/Verify/"
	payURL     = "https://payment.payfa.ir/v2/api/Transaction/Pay/"
)

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Payfa.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Payfa.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("payfa: the config has no api key")
	}
	return &Gateway{cfg: cfg, header: http.Header{"X-Api-Key": {cfg.APIKey}}, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type requestBody struct {
	Amount       int64  `json:"amount"`
	CallbackURL  string `json:"callbackUrl"`
	MobileNumber string `json:"mobileNumber,omitempty"`
	InvoiceID    string `json:"invoiceId"`
	CardNumber   string `json:"cardNumber,omitempty"`
}

type answer struct {
	PaymentID     kit.Text `json:"paymentId"`
	TransactionID kit.Text `json:"transactionId"`
	Title         string   `json:"title"`
	Message       string   `json:"message"`
	Detail        string   `json:"detail"`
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
	a, _, err := g.call(ctx, requestURL, requestBody{
		Amount:       rials,
		CallbackURL:  callback,
		MobileNumber: kit.Mobile(inv.Payer.Mobile),
		InvoiceID:    tx.OrderID,
		CardNumber:   card,
	})
	if err != nil {
		return nil, err
	}
	if a.PaymentID == "" {
		return nil, errors.New("the answer of the gateway has no payment id")
	}
	tx.ID = a.PaymentID.String()
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL + url.PathEscape(tx.ID)},
	}, nil
}

// Verify confirms the payment. The callback has the parameter paymentId.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "paymentId", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	a, fields, err := g.call(ctx, verifyURL+url.PathEscape(tx.ID), nil)
	if err != nil {
		return nil, err
	}
	if a.TransactionID == "" {
		return nil, errors.New("the answer of the gateway has no transaction id")
	}
	tx.ReferenceID = a.TransactionID.String()
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// call posts to the gateway, and fails with its refusal unless it answers
// with HTTP 200.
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
		message := cmp.Or(a.Message, a.Title, a.Detail, "خطای ناشناخته ای رخ داده است.")
		return nil, nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return &a, fields, nil
}
