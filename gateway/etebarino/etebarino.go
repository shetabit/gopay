// Package etebarino is the gateway of Etebarino, https://etebarino.com, which
// sells on credit.
package etebarino

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "etebarino"

const (
	requestURL = "https://api.etebarino.com/public/merchant/request-payment"
	verifyURL  = "https://api.etebarino.com/public/merchant/verify-payment"
	payURL     = "https://panel.etebarino.com/gateway/public/ipg"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	MerchantID  string
	TerminalID  string
	Username    string // the user of the terminal
	Password    string // the password of the terminal
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using etebarino"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Etebarino.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Etebarino.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.TerminalID == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("etebarino: the config needs a merchant id, a terminal id, a username and a password")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using etebarino"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Item is an item of a payment, which Etebarino gives credit for.
type Item struct {
	ProductGroup int // the code of the group of the product, from Etebarino
	Amount       gopay.Money
	Description  string
}

// Items is the option of the items of the payment, which Purchase needs.
// They must add up to the amount of the invoice.
type Items []Item

// Gateway returns the name of the gateway that takes the option.
func (Items) Gateway() string { return Name }

type credentials struct {
	TerminalCode    string `json:"terminalCode"`
	TerminalUser    string `json:"terminalUser"`
	MerchantCode    string `json:"merchantCode"`
	TerminalPass    string `json:"terminalPass"`
	MerchantRefCode int64  `json:"merchantRefCode"`
}

type item struct {
	ProductGroup int    `json:"productGroup"`
	Amount       int64  `json:"amount"`
	Description  string `json:"description"`
}

type purchaseRequest struct {
	credentials
	Description  string `json:"description"`
	ReturnURL    string `json:"returnUrl"`
	PaymentItems []item `json:"paymentItems"`
}

type verifyRequest struct {
	credentials
	ReferenceCode string `json:"referenceCode"`
}

func (g *Gateway) credentials(tx gopay.Transaction) credentials {
	return credentials{
		TerminalCode:    g.cfg.TerminalID,
		TerminalUser:    g.cfg.Username,
		MerchantCode:    g.cfg.MerchantID,
		TerminalPass:    g.cfg.Password,
		MerchantRefCode: kit.NumericID(tx.OrderID),
	}
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice needs the Items option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	items, err := g.items(inv)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	resp, err := g.http.JSON(ctx, http.MethodPost, requestURL, nil, purchaseRequest{
		credentials:  g.credentials(tx),
		Description:  kit.Description(inv, g.cfg.Description),
		ReturnURL:    callback,
		PaymentItems: items,
	})
	if err != nil {
		return nil, err
	}
	if !resp.OK() {
		return nil, &kit.Refusal{Message: resp.Text()}
	}
	tx.ID = token(resp)
	if tx.ID == "" {
		return nil, resp.Unexpected(errors.New("no token"))
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL, Fields: map[string]string{"token": tx.ID}},
	}, nil
}

// items returns the items of the Items option, in rials.
func (g *Gateway) items(inv gopay.Invoice) ([]item, error) {
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	var items []item
	for _, o := range inv.Options {
		option, ok := o.(Items)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		for _, it := range option {
			amount, err := kit.Rials(it.Amount)
			if err != nil {
				return nil, err
			}
			items = append(items, item{ProductGroup: it.ProductGroup, Amount: amount, Description: it.Description})
			rials -= amount
		}
	}
	switch {
	case len(items) == 0:
		return nil, fmt.Errorf("%w: the invoice has no etebarino.Items option", gopay.ErrMissingData)
	case rials != 0:
		return nil, fmt.Errorf("%w: the items do not add up to the amount of the invoice", gopay.ErrInvalidAmount)
	}
	return items, nil
}

// token returns the token of the answer: the answer itself, or its token.
func token(resp *httpx.Response) string {
	var a struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(resp.Body, &a) == nil {
		return a.Token
	}
	var text string
	if json.Unmarshal(resp.Body, &text) == nil {
		return text
	}
	return resp.Text()
}

// Verify confirms the payment. The callback has the parameter referenceCode,
// which the verification needs.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	reference := params.Get("referenceCode")
	if reference == "" {
		return nil, fmt.Errorf("%w: the callback has no referenceCode", gopay.ErrMissingData)
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, verifyURL, nil,
		verifyRequest{credentials: g.credentials(tx), ReferenceCode: reference})
	if err != nil {
		return nil, err
	}
	if !resp.OK() {
		return nil, &kit.Refusal{Message: resp.Text()}
	}
	tx.ReferenceID = reference
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{"referenceNo": reference}}, nil
}
