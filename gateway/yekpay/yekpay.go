// Package yekpay is the gateway of Yekpay, https://yekpay.com, which takes
// payments in foreign currencies, through its SOAP service.
package yekpay

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/soap"
)

// Name is the name of the gateway.
const Name = "yekpay"

const (
	serverURL = "https://gate.yekpay.com/api/payment/server"
	namespace = "https://gate.yekpay.com/api/payment/server/app/http/controllers/api/paymentcontroller"
	payURL    = "https://gate.yekpay.com/api/payment/start/"
)

// codes are the ISO 4217 numbers of the currencies that Yekpay takes.
var codes = map[gopay.Currency]int{
	"EUR": 978, "IRR": 364, "CHF": 756, "AED": 784, "CNY": 156, "GBP": 826, "JPY": 392, "RUB": 643, "TRY": 949,
}

// Config configures the gateway.
type Config struct {
	MerchantID  string         // required
	Currency    gopay.Currency // the currency the merchant receives; empty means IRR
	CallbackURL string         // where the gateway sends the payer back to, unless the invoice has its own
	Description string         // the description of invoices without one; empty means "payment using yekpay"
	HTTPClient  *http.Client
}

// Customer is the option that tells Yekpay the address of the payer, and
// the names, unless Yekpay is to take them from the name of the payer: its
// first word, and the rest.
type Customer struct {
	FirstName  string
	LastName   string
	Address    string
	Country    string
	PostalCode string
	City       string
}

// Gateway returns the name of the gateway that takes the option.
func (Customer) Gateway() string { return Name }

// Gateway is the gateway of Yekpay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Yekpay.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("yekpay: the config has no merchant id")
	}
	cfg.Currency = cmp.Or(cfg.Currency, "IRR")
	if _, ok := codes[cfg.Currency]; !ok {
		return nil, fmt.Errorf("yekpay: Yekpay pays no %s", cfg.Currency)
	}
	if cfg.Description == "" {
		cfg.Description = "payment using yekpay"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type answer struct {
	Code        kit.Text `json:"Code"`
	Description string   `json:"Description"`
	Message     string   `json:"message"`
	Authority   string   `json:"Authority"`
	Reference   kit.Text `json:"Reference"`
}

// call calls the operation, whose result is JSON, and decodes the result
// into v and into fields. It fails with the refusal of the gateway unless
// the code of the result is 100.
func (g *Gateway) call(ctx context.Context, operation string, v *answer, params ...soap.Param) (map[string]any, error) {
	params = append([]soap.Param{{Name: "merchantId", Value: g.cfg.MerchantID}}, params...)
	a, err := soap.Call(ctx, g.http, serverURL, namespace+"/#"+operation, soap.Request{
		Namespace: namespace, Operation: operation, Params: []soap.Param{{Name: "parameters", Params: params}},
	})
	if err != nil {
		return nil, err
	}
	result := []byte(a.Get("result"))
	var fields map[string]any
	if kit.Decode(result, &fields) != nil || kit.Decode(result, v) != nil {
		return nil, errors.New("the result of the gateway is not JSON")
	}
	if v.Code != "100" {
		return nil, &kit.Refusal{Code: v.Code.String(), Message: cmp.Or(v.Description, v.Message, "payment failed")}
	}
	return fields, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// amount is in its own currency, which Yekpay must take, and the order
// number is the order id of the transaction. The invoice takes the
// Customer option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.Positive(inv.Amount); err != nil {
		return nil, err
	}
	from, ok := codes[inv.Amount.Currency]
	if !ok {
		return nil, fmt.Errorf("%w: Yekpay takes no %s", gopay.ErrInvalidAmount, inv.Amount.Currency)
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	var customer Customer
	for _, o := range inv.Options {
		c, ok := o.(Customer)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		customer = c
	}
	if customer.FirstName == "" && customer.LastName == "" {
		customer.FirstName, customer.LastName, _ = strings.Cut(strings.TrimSpace(inv.Payer.Name), " ")
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	var a answer
	if _, err := g.call(ctx, "request", &a,
		soap.Param{Name: "amount", Value: inv.Amount.Decimal()},
		soap.Param{Name: "callback", Value: callback},
		soap.Param{Name: "orderNumber", Value: tx.OrderID},
		soap.Param{Name: "fromCurrencyCode", Value: strconv.Itoa(from)},
		soap.Param{Name: "toCurrencyCode", Value: strconv.Itoa(codes[g.cfg.Currency])},
		soap.Param{Name: "firstName", Value: customer.FirstName},
		soap.Param{Name: "lastName", Value: customer.LastName},
		soap.Param{Name: "email", Value: inv.Payer.Email},
		soap.Param{Name: "mobile", Value: inv.Payer.Mobile},
		soap.Param{Name: "address", Value: customer.Address},
		soap.Param{Name: "country", Value: customer.Country},
		soap.Param{Name: "postalCode", Value: customer.PostalCode},
		soap.Param{Name: "city", Value: customer.City},
		soap.Param{Name: "description", Value: kit.Description(inv, g.cfg.Description)},
	); err != nil {
		return nil, err
	}
	if a.Authority == "" {
		return nil, errors.New("the answer of the gateway has no authority")
	}
	tx.ID = a.Authority
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: payURL + url.PathEscape(tx.ID)}}, nil
}

// Verify confirms the payment. The callback has the parameter authority.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "authority", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var a answer
	fields, err := g.call(ctx, "verify", &a, soap.Param{Name: "authority", Value: tx.ID})
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = a.Reference.String()
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}
