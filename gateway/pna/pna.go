// Package pna is the gateway of Pardakht Novin Arian, https://pna.co.ir.
package pna

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "pna"

const (
	saleURL    = "https://pna.shaparak.ir/mhipg/api/Payment/NormalSale"
	confirmURL = "https://pna.shaparak.ir/mhipg/api/Payment/confirm"
	payURL     = "https://pna.shaparak.ir/mhui/home/index/"
)

const unknownError = "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"

// Config configures the gateway.
type Config struct {
	CorporationPin string // required
	CallbackURL    string // where the gateway sends the payer back to, unless the invoice has its own
	Description    string // the description of invoices without one; empty means "payment using pna"
	HTTPClient     *http.Client
}

// Gateway is the gateway of Pardakht Novin Arian.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Pardakht Novin Arian.
func New(cfg Config) (*Gateway, error) {
	if cfg.CorporationPin == "" {
		return nil, errors.New("pna: the config has no corporation pin")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using pna"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type saleRequest struct {
	CorporationPin string `json:"CorporationPin"`
	Amount         int64  `json:"Amount"`
	OrderID        string `json:"OrderId"`
	CallBackURL    string `json:"CallBackUrl"`
	AdditionalData string `json:"AdditionalData"`
	Originator     string `json:"Originator,omitempty"`
}

type answer struct {
	Status           kit.Text        `json:"status"`
	Message          string          `json:"message"`
	Title            string          `json:"title"`
	Errors           json.RawMessage `json:"errors"`
	Token            string          `json:"token"`
	RRN              kit.Text        `json:"rrn"`
	CardNumberMasked string          `json:"cardNumberMasked"`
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
	resp, err := g.http.JSON(ctx, http.MethodPost, saleURL, nil, saleRequest{
		CorporationPin: g.cfg.CorporationPin,
		Amount:         rials,
		OrderID:        strconv.FormatInt(kit.NumericID(tx.OrderID), 10),
		CallBackURL:    callback,
		AdditionalData: kit.Description(inv, g.cfg.Description),
		Originator:     kit.Mobile(inv.Payer.Mobile),
	})
	if err != nil {
		return nil, err
	}
	var a answer
	switch err := resp.Decode(&a); {
	case err != nil:
		return nil, err
	case len(a.Errors) > 0 && string(a.Errors) != "null":
		return nil, &kit.Refusal{Code: cmp.Or(a.Status.String(), "400"), Message: cmp.Or(a.Title, "اطلاعات وارد شده اشتباه می باشد.")}
	case a.Status != "0":
		return nil, &kit.Refusal{Code: a.Status.String(), Message: cmp.Or(a.Message, unknownError)}
	case a.Token == "":
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL + url.PathEscape(tx.ID)},
	}, nil
}

type confirmRequest struct {
	CorporationPin string `json:"CorporationPin"`
	Token          string `json:"Token"`
}

// Verify confirms the payment. The callback has the parameter Token.
//
// Like multipay, it takes the status 2 of the gateway for a success.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	for _, name := range []string{"Token", "token"} {
		if err := kit.SameID(params, name, tx.ID); err != nil {
			return nil, err
		}
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, confirmURL, nil, confirmRequest{CorporationPin: g.cfg.CorporationPin, Token: tx.ID})
	if err != nil {
		return nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Status != "0" && a.Status != "2" || a.RRN == "" || a.RRN == "0" {
		return nil, &kit.Refusal{Code: a.Status.String(), Message: cmp.Or(a.Message, unknownError)}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	tx.ReferenceID = a.RRN.String()
	return &gopay.Receipt{Transaction: tx, Card: a.CardNumberMasked, Details: kit.Details(fields)}, nil
}
