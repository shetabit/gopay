// Package vandar is the gateway of Vandar, https://vandar.io.
package vandar

import (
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
const Name = "vandar"

const (
	sendURL   = "https://ipg.vandar.io/api/v3/send"
	verifyURL = "https://ipg.vandar.io/api/v3/verify"
	payURL    = "https://ipg.vandar.io/v3/"
)

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using vandar"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Vandar.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Vandar.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("vandar: the config has no api key")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using vandar"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type sendRequest struct {
	APIKey          string `json:"api_key"`
	Amount          int64  `json:"amount"`
	CallbackURL     string `json:"callback_url"`
	Description     string `json:"description,omitempty"`
	MobileNumber    string `json:"mobile_number,omitempty"`
	NationalCode    string `json:"national_code,omitempty"`
	ValidCardNumber string `json:"valid_card_number,omitempty"`
	FactorNumber    string `json:"factorNumber"`
}

type answer struct {
	Status     kit.Text        `json:"status"`
	Token      string          `json:"token"`
	TransID    kit.Text        `json:"transId"`
	CardNumber string          `json:"cardNumber"`
	Error      json.RawMessage `json:"error"`
	Errors     json.RawMessage `json:"errors"`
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
	a, _, err := g.call(ctx, sendURL, sendRequest{
		APIKey:          g.cfg.APIKey,
		Amount:          rials,
		CallbackURL:     callback,
		Description:     kit.Description(inv, g.cfg.Description),
		MobileNumber:    kit.Mobile(inv.Payer.Mobile),
		NationalCode:    inv.Payer.NationalCode,
		ValidCardNumber: card,
		FactorNumber:    tx.OrderID,
	})
	if err != nil {
		return nil, err
	}
	if a.Token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	APIKey string `json:"api_key"`
	Token  string `json:"token"`
}

// Verify confirms the payment. The callback has the parameters token and
// payment_status.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if params.Get("payment_status") == "FAILED" {
		return nil, &kit.Refusal{Message: "پرداخت با شکست مواجه شد.", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	a, fields, err := g.call(ctx, verifyURL, verifyRequest{APIKey: g.cfg.APIKey, Token: tx.ID})
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = a.TransID.String()
	if tx.ReferenceID == "" {
		tx.ReferenceID = tx.ID
	}
	return &gopay.Receipt{Transaction: tx, Card: a.CardNumber, Details: kit.Details(fields)}, nil
}

// call posts to the gateway, and fails with its refusal unless the status
// of its answer is 1.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*answer, map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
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
		message := kit.Messages(a.Errors)
		if message == "" {
			message = kit.Messages(a.Error)
		}
		if message == "" {
			message = "خطای ناشناخته ای رخ داده است."
		}
		return nil, nil, &kit.Refusal{Code: a.Status.String(), Message: message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return &a, fields, nil
}
