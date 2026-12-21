// Package poolam is the gateway of Poolam, https://poolam.ir.
package poolam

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
const Name = "poolam"

const (
	requestURL = "https://poolam.ir/invoice/request/"
	checkURL   = "https://poolam.ir/invoice/check/"
	payURL     = "https://poolam.ir/invoice/pay/"
)

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Poolam.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Poolam.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("poolam: the config has no api key")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type answer struct {
	Status           kit.Text `json:"status"`
	InvoiceKey       string   `json:"invoice_key"`
	BankCode         kit.Text `json:"bank_code"`
	ErrorDescription string   `json:"errorDescription"`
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
	a, _, err := g.call(ctx, requestURL, url.Values{
		"api_key": {g.cfg.APIKey}, "amount": {strconv.FormatInt(rials, 10)}, "return_url": {callback},
	})
	if err != nil {
		return nil, err
	}
	if a.InvoiceKey == "" {
		return nil, errors.New("the answer of the gateway has no invoice key")
	}
	tx := gopay.Transaction{Gateway: Name, ID: a.InvoiceKey, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL + url.PathEscape(tx.ID)},
	}, nil
}

// Verify confirms the payment. The callback has the parameter invoice_key.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "invoice_key", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	a, fields, err := g.call(ctx, checkURL+url.PathEscape(tx.ID), url.Values{"api_key": {g.cfg.APIKey}})
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = a.BankCode.String()
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// call posts the form to the gateway, and fails with its refusal unless the
// status of its answer is 1.
func (g *Gateway) call(ctx context.Context, endpoint string, form url.Values) (*answer, map[string]any, error) {
	resp, err := g.http.Form(ctx, http.MethodPost, endpoint, nil, form)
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
	if a.Status != "1" {
		message := cmp.Or(a.ErrorDescription, "خطای ناشناخته ای رخ داده است.")
		return nil, nil, &kit.Refusal{Code: a.Status.String(), Message: message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return &a, fields, nil
}
