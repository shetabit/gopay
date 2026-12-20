// Package panapal is the gateway of Panapal (Paanapardakht), https://paanapardakht.com.
//
// It takes payments in whole tomans.
package panapal

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/gooya"
)

// Name is the name of the gateway.
const Name = "panapal"

// Config configures the gateway.
type Config struct {
	MerchantID  string       // required
	CallbackURL string       // where the gateway sends the payer back to, unless the invoice has its own
	Description string       // the description of invoices without one
	HTTPClient  *http.Client // nil means a client that gives up after 30 seconds
}

// Gateway is the gateway of Panapal (Paanapardakht).
type Gateway struct {
	g *gooya.Gateway
}

// New returns the gateway of Panapal (Paanapardakht).
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("panapal: the config has no merchant id")
	}
	return &Gateway{g: gooya.New(gooya.Config{
		Gateway:     Name,
		BaseURL:     "https://paanapardakht.com",
		MerchantID:  cfg.MerchantID,
		CallbackURL: cfg.CallbackURL,
		Description: cfg.Description,
		HTTPClient:  cfg.HTTPClient,
	})}, nil
}

// Purchase registers the payment and sends the payer to the payment page.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	return g.g.Purchase(ctx, inv)
}

// Verify confirms the payment. The callback has the parameters
// PaymentStatus, Authority and InvoiceID.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	return g.g.Verify(ctx, tx, params)
}
