// Package torobpay is the gateway of Torob Pay, https://torobpay.com, which
// sells on credit.
//
// A payment is verified once the payer pays, and the merchant then settles
// it, cancels it, or changes its cart, such as when an item cannot be
// delivered. Torob Pay pays the merchant for settled payments only.
package torobpay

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
const Name = "torobpay"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL      string // empty means https://cpg.torobpay.com
	ClientID     string
	ClientSecret string
	Username     string
	Password     string
	CallbackURL  string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient   *http.Client
}

// Cart is the option of what a payment is of, beyond the items of its
// invoice. The amount of the invoice is what the payer pays through Torob
// Pay: the total of the cart less the discount and the external source.
type Cart struct {
	Shipping         gopay.Money
	Tax              gopay.Money
	ShippingIncluded bool // whether the prices of the items include the shipment
	TaxIncluded      bool // whether the prices of the items include the tax
	Discount         gopay.Money
	ExternalSource   gopay.Money    // the part the payer pays from another source, such as a wallet
	Commissions      map[string]int // the commission types of Torob Pay for the items, by their ids
}

// Gateway returns the name of the gateway that takes the option.
func (Cart) Gateway() string { return Name }

// Customer is the option of where the payer lives, which Torob Pay takes
// for its credit.
type Customer struct {
	Address           string
	PostalCode        string
	City              string
	Province          string
	RegistrationPhone string // the phone number the payer has with the merchant
}

// Gateway returns the name of the gateway that takes the option.
func (Customer) Gateway() string { return Name }

// Gateway is the gateway of Torob Pay. Its access token serves all of its
// payments.
type Gateway struct {
	fms *fms.Gateway
}

// New returns the gateway of Torob Pay.
func New(cfg Config) (*Gateway, error) {
	g, err := fms.New(fms.Config{
		Gateway:     Name,
		BaseURL:     cmp.Or(cfg.BaseURL, "https://cpg.torobpay.com"),
		MethodType:  "ONLINE_CREDIT",
		ClientID:    cfg.ClientID,
		Secret:      cfg.ClientSecret,
		Username:    cfg.Username,
		Password:    cfg.Password,
		CallbackURL: cfg.CallbackURL,
		Mobile:      kit.Mobile,
		TokenField:  "payment_token",
		Parse:       parse,
		HTTPClient:  cfg.HTTPClient,
	})
	if err != nil {
		return nil, err
	}
	return &Gateway{fms: g}, nil
}

func parse(o gopay.Option, cart *fms.Cart, fields map[string]any) bool {
	switch o := o.(type) {
	case Cart:
		*cart = fms.Cart(o)
	case Customer:
		for name, value := range map[string]string{
			"address": o.Address, "postalCode": o.PostalCode, "city": o.City, "province": o.Province,
			"registration_phone_number": o.RegistrationPhone,
		} {
			if value != "" {
				fields[name] = value
			}
		}
	case fullName:
		fields["customer_full_name"] = string(o)
	default:
		return false
	}
	return true
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice needs items, and takes the options Cart and Customer.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	return g.fms.Purchase(ctx, withName(inv))
}

// withName adds the name of the payer to the options of the invoice.
func withName(inv gopay.Invoice) gopay.Invoice {
	if inv.Payer.Name != "" {
		inv.Options = append(inv.Options[:len(inv.Options):len(inv.Options)], fullName(inv.Payer.Name))
	}
	return inv
}

type fullName string

func (fullName) Gateway() string { return Name }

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

// CheckEligibility tells whether Torob Pay gives the payer credit for the
// amount of the invoice.
func (g *Gateway) CheckEligibility(ctx context.Context, inv gopay.Invoice) (*gopay.Eligibility, error) {
	return g.fms.CheckEligibility(ctx, inv)
}

// Settle settles the verified payment, so that Torob Pay pays the merchant.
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
	return g.fms.Update(ctx, tx, withName(inv))
}
