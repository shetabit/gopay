// Package snapppay is the gateway of Snapp Pay, https://snapppay.ir, which
// sells in installments.
//
// A payment is verified once the payer pays, and the merchant then settles
// it, cancels it, or changes its cart, such as when an item cannot be
// delivered. Snapp Pay pays the merchant for settled payments only.
package snapppay

import (
	"cmp"
	"context"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/fms"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "snapppay"

// StagingURL is the URL of the API of Snapp Pay for tests.
const StagingURL = "https://fms-gateway-staging.apps.public.teh-1.snappcloud.io"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL      string // the URL of the API that Snapp Pay gives the merchant; empty means StagingURL
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	CallbackURL  string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient   *http.Client
}

// Cart is the option of what a payment is of, beyond the items of its
// invoice. The amount of the invoice is what the payer pays through Snapp
// Pay: the total of the cart less the discount and the external source.
type Cart struct {
	Shipping         gopay.Money
	Tax              gopay.Money
	ShippingIncluded bool // whether the prices of the items include the shipment
	TaxIncluded      bool // whether the prices of the items include the tax
	Discount         gopay.Money
	ExternalSource   gopay.Money    // the part the payer pays from another source, such as a wallet
	Commissions      map[string]int // the commission types of Snapp Pay for the items, by their ids
}

// Gateway returns the name of the gateway that takes the option.
func (Cart) Gateway() string { return Name }

// Gateway is the gateway of Snapp Pay. Its access token serves all of its
// payments.
type Gateway struct {
	fms *fms.Gateway
}

// New returns the gateway of Snapp Pay.
func New(cfg Config) (*Gateway, error) {
	g, err := fms.New(fms.Config{
		Gateway:     Name,
		BaseURL:     cmp.Or(cfg.BaseURL, StagingURL),
		MethodType:  "INSTALLMENT",
		ClientID:    cfg.ClientID,
		Secret:      cfg.ClientSecret,
		Username:    cfg.Username,
		Password:    cfg.Password,
		CallbackURL: cfg.CallbackURL,
		Mobile:      func(m string) string { return "+" + kit.InternationalMobile(m) },
		Parse: func(o gopay.Option, cart *fms.Cart, _ map[string]any) bool {
			c, ok := o.(Cart)
			if ok {
				*cart = fms.Cart(c)
			}
			return ok
		},
		HTTPClient: cfg.HTTPClient,
	})
	if err != nil {
		return nil, err
	}
	return &Gateway{fms: g}, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice needs items, and takes the Cart option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	return g.fms.Purchase(ctx, inv)
}

// Verify confirms the payment. The callback has the parameter state. If the
// gateway does not answer, Verify asks the status of the payment, and fails
// with gopay.ErrPending unless it is verified.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	return g.fms.Verify(ctx, tx, params)
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	return g.fms.Inquire(ctx, tx)
}

// CheckEligibility tells whether Snapp Pay gives the payer credit for the
// amount of the invoice.
func (g *Gateway) CheckEligibility(ctx context.Context, inv gopay.Invoice) (*gopay.Eligibility, error) {
	return g.fms.CheckEligibility(ctx, inv)
}

// Settle settles the verified payment, so that Snapp Pay pays the merchant.
func (g *Gateway) Settle(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.fms.Settle(ctx, tx)
}

// Cancel cancels the verified payment before it is settled.
func (g *Gateway) Cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.fms.Cancel(ctx, tx)
}

// Refund reverts the settled payment, in whole.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.fms.Refund(ctx, tx)
}

// Update changes the amount and the cart of the verified payment to those of
// the invoice, before it is settled.
func (g *Gateway) Update(ctx context.Context, tx gopay.Transaction, inv gopay.Invoice) (*gopay.Receipt, error) {
	return g.fms.Update(ctx, tx, inv)
}
