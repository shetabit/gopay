// Package minipay is the gateway of Minipay, https://minipay.me, which sells
// in installments.
package minipay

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
const Name = "minipay"

const (
	requestURL = "https://v1.minipay.me/api/pg/request/"
	verifyURL  = "https://v1.minipay.me/api/pg/verify/"
	payURL     = "https://ipg.minipay.me/"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using minipay"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Minipay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Minipay.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("minipay: the config has no merchant id")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using minipay"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type requestBody struct {
	MerchantID  string            `json:"merchant_id"`
	Amount      int64             `json:"amount"`
	CallbackURL string            `json:"callback_url"`
	Description string            `json:"description"`
	Metadata    map[string]string `json:"metadata"`
}

type verifyBody struct {
	MerchantID string `json:"merchant_id"`
	Authority  string `json:"authority"`
	Amount     int64  `json:"amount"`
}

type answer struct {
	Data struct {
		Authority string   `json:"authority"`
		ID        kit.Text `json:"id"`
	} `json:"data"`
	Messages []struct {
		Text string `json:"text"`
	} `json:"messages"`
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
	metadata := map[string]string{"order_id": tx.OrderID}
	if inv.Payer.Mobile != "" {
		metadata["mobile"] = kit.Mobile(inv.Payer.Mobile)
	}
	if inv.Payer.Email != "" {
		metadata["email"] = inv.Payer.Email
	}
	a, _, err := g.call(ctx, requestURL, requestBody{
		MerchantID:  g.cfg.MerchantID,
		Amount:      rials,
		CallbackURL: callback,
		Description: kit.Description(inv, g.cfg.Description),
		Metadata:    metadata,
	}, "خطا در هنگام درخواست برای پرداخت رخ داده است.")
	if err != nil {
		return nil, err
	}
	if a.Data.Authority == "" {
		return nil, errors.New("the answer of the gateway has no authority")
	}
	tx.ID = a.Data.Authority
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL + "?" + url.Values{"authority": {tx.ID}}.Encode()},
	}, nil
}

// Verify confirms the payment. The callback has the parameter Authority.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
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
	a, fields, err := g.call(ctx, verifyURL, verifyBody{MerchantID: g.cfg.MerchantID, Authority: tx.ID, Amount: rials},
		"تراکنش تایید نشد.")
	if err != nil {
		return nil, err
	}
	if a.Data.ID == "" {
		return nil, errors.New("the answer of the gateway has no id")
	}
	tx.ReferenceID = a.Data.ID.String()
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// call posts to the gateway, and fails with its refusal unless it answers
// with HTTP 200. It returns the data of the answer as fields too.
func (g *Gateway) call(ctx context.Context, endpoint string, body any, failure string) (*answer, map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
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
	if !resp.OK() {
		message := failure
		if len(a.Messages) > 0 {
			message = cmp.Or(a.Messages[0].Text, failure)
		}
		return nil, nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: message}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return &a, fields.Data, nil
}
