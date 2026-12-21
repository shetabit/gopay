// Package xendit is the gateway of Xendit, https://xendit.co, through its
// invoices.
package xendit

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "xendit"

const apiURL = "https://api.xendit.co/"

// Config configures the gateway.
type Config struct {
	SecretKey   string // required
	CallbackURL string // where Xendit sends the payer back to, unless the invoice has its own
	FailureURL  string // where Xendit sends the payer whose payment fails; empty means the callback URL
	Description string // the description of invoices without one; empty means "Payment via Xendit"
	// InvoiceDuration is how long the payer has to pay; 0 means 24 hours.
	InvoiceDuration time.Duration
	// PaymentMethods are the payment methods of the invoice, such as
	// EWALLET. Nil means those of the account.
	PaymentMethods []string
	HTTPClient     *http.Client
}

// Gateway is the gateway of Xendit.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Xendit.
func New(cfg Config) (*Gateway, error) {
	if cfg.SecretKey == "" {
		return nil, errors.New("xendit: the config has no secret key")
	}
	if cfg.Description == "" {
		cfg.Description = "Payment via Xendit"
	}
	if cfg.InvoiceDuration <= 0 {
		cfg.InvoiceDuration = 24 * time.Hour
	}
	auth := base64.StdEncoding.EncodeToString([]byte(cfg.SecretKey + ":"))
	return &Gateway{cfg: cfg, header: http.Header{"Authorization": {"Basic " + auth}}, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type customer struct {
	GivenNames   string `json:"given_names,omitempty"`
	Email        string `json:"email,omitempty"`
	MobileNumber string `json:"mobile_number,omitempty"`
}

type item struct {
	Name     string      `json:"name"`
	Quantity int         `json:"quantity"`
	Price    json.Number `json:"price"`
	Category string      `json:"category,omitempty"`
	URL      string      `json:"url,omitempty"`
}

type invoiceRequest struct {
	ExternalID         string            `json:"external_id"`
	Amount             json.Number       `json:"amount"`
	Currency           gopay.Currency    `json:"currency"`
	Description        string            `json:"description"`
	InvoiceDuration    int64             `json:"invoice_duration"`
	PayerEmail         string            `json:"payer_email,omitempty"`
	Customer           *customer         `json:"customer,omitempty"`
	SuccessRedirectURL string            `json:"success_redirect_url"`
	FailureRedirectURL string            `json:"failure_redirect_url"`
	PaymentMethods     []string          `json:"payment_methods,omitempty"`
	Items              []item            `json:"items,omitempty"`
	Metadata           map[string]string `json:"metadata"`
}

type invoice struct {
	ID                 string   `json:"id"`
	InvoiceURL         string   `json:"invoice_url"`
	ExternalID         string   `json:"external_id"`
	Status             string   `json:"status"`
	Amount             kit.Text `json:"amount"`
	Currency           string   `json:"currency"`
	PaymentID          string   `json:"payment_id"`
	PaymentMethod      string   `json:"payment_method"`
	PaymentChannel     string   `json:"payment_channel"`
	PaymentDestination string   `json:"payment_destination"`
	PaidAt             string   `json:"paid_at"`
}

func (inv *invoice) details() map[string]string {
	details := map[string]string{
		"invoice":             inv.ID,
		"external_id":         inv.ExternalID,
		"status":              inv.Status,
		"amount":              inv.Amount.String(),
		"currency":            inv.Currency,
		"payment_id":          inv.PaymentID,
		"payment_method":      inv.PaymentMethod,
		"payment_channel":     inv.PaymentChannel,
		"payment_destination": inv.PaymentDestination,
		"paid_at":             inv.PaidAt,
	}
	for name, value := range details {
		if value == "" {
			delete(details, name)
		}
	}
	return details
}

// number returns the amount in the main unit of its currency, as Xendit
// takes it: 10.5 for ten dollars and fifty cents.
func number(m gopay.Money) json.Number {
	decimal := m.Decimal()
	if strings.Contains(decimal, ".") {
		decimal = strings.TrimSuffix(strings.TrimRight(decimal, "0"), ".")
	}
	return json.Number(decimal)
}

// Purchase creates an invoice of Xendit and sends the payer to it. The items
// of the invoice are its items.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	if err := kit.Positive(inv.Amount); err != nil {
		return nil, err
	}
	items, err := kit.Items(inv)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	body := invoiceRequest{
		ExternalID:         tx.OrderID,
		Amount:             number(inv.Amount),
		Currency:           inv.Amount.Currency,
		Description:        kit.Description(inv, g.cfg.Description),
		InvoiceDuration:    int64(g.cfg.InvoiceDuration / time.Second),
		PayerEmail:         inv.Payer.Email,
		SuccessRedirectURL: callback,
		FailureRedirectURL: cmp.Or(g.cfg.FailureURL, callback),
		PaymentMethods:     g.cfg.PaymentMethods,
		Metadata:           map[string]string{"order_id": tx.OrderID},
	}
	if c := (customer{GivenNames: inv.Payer.Name, Email: inv.Payer.Email, MobileNumber: inv.Payer.Mobile}); c != (customer{}) {
		body.Customer = &c
	}
	for _, it := range items {
		body.Items = append(body.Items, item{Name: it.Name, Quantity: it.Quantity, Price: number(it.Price), Category: it.Category, URL: it.URL})
	}
	var created invoice
	if err := g.call(ctx, http.MethodPost, "v2/invoices", body, &created); err != nil {
		return nil, err
	}
	if created.ID == "" || created.InvoiceURL == "" {
		return nil, errors.New("the answer of the gateway has no invoice id or url")
	}
	tx.ID = created.ID
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: created.InvoiceURL}}, nil
}

// Verify confirms the payment. Verify needs no parameters of the callback,
// but checks the id of the invoice in them, as the webhook of Xendit has
// it.
//
// It fails with gopay.ErrPending for an invoice the payer can still pay.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "id", tx.ID); err != nil {
		return nil, err
	}
	got, err := g.invoice(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch got.Status {
	case "PAID", "SETTLED":
	case "PENDING":
		return nil, &kit.Refusal{Code: got.Status, Message: "the payer has not paid yet", Err: gopay.ErrPending}
	default:
		return nil, &kit.Refusal{Code: got.Status, Message: "the payer did not pay", Err: gopay.ErrNotPaid}
	}
	amount, err := gopay.ParseMoney(got.Amount.String(), gopay.Currency(got.Currency))
	if err != nil || amount != tx.Amount {
		return nil, &kit.Refusal{Message: "the invoice is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = cmp.Or(got.PaymentID, got.ID)
	return &gopay.Receipt{Transaction: tx, Details: got.details()}, nil
}

var statuses = map[string]gopay.Status{
	"PENDING": gopay.StatusPending,
	"PAID":    gopay.StatusPaid,
	"SETTLED": gopay.StatusSettled,
	"EXPIRED": gopay.StatusFailed,
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	got, err := g.invoice(ctx, tx)
	if err != nil {
		return nil, err
	}
	status, ok := statuses[got.Status]
	if !ok {
		status = gopay.StatusUnknown
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: got.details()}, nil
}

// Cancel expires the invoice, so that the payer can no longer pay it.
func (g *Gateway) Cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.cancel(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpCancel, err)
}

func (g *Gateway) cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var expired invoice
	if err := g.call(ctx, http.MethodPost, "invoices/"+url.PathEscape(tx.ID)+"/expire!", nil, &expired); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: expired.details()}, nil
}

func (g *Gateway) invoice(ctx context.Context, tx gopay.Transaction) (*invoice, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var got invoice
	if err := g.call(ctx, http.MethodGet, "v2/invoices/"+url.PathEscape(tx.ID), nil, &got); err != nil {
		return nil, err
	}
	return &got, nil
}

// call calls the API, and fails with the error of Xendit if it answers with
// one.
func (g *Gateway) call(ctx context.Context, method, path string, body, v any) error {
	var (
		resp *httpx.Response
		err  error
	)
	if body == nil {
		resp, err = g.http.Do(ctx, method, apiURL+path, g.header, nil)
	} else {
		resp, err = g.http.JSON(ctx, method, apiURL+path, g.header, body)
	}
	if err != nil {
		return err
	}
	if !resp.OK() {
		var e struct {
			ErrorCode string `json:"error_code"`
			Message   string `json:"message"`
		}
		if err := resp.Decode(&e); err != nil {
			return err
		}
		return &kit.Refusal{Code: e.ErrorCode, Message: e.Message}
	}
	return resp.Decode(v)
}
