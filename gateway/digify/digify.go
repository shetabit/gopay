// Package digify is the gateway of Digify.
package digify

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "digify"

// Config configures the gateway.
type Config struct {
	BaseURL         string // required: the URL of the gateway, as Digify gave it
	APIKey          string // required
	CallbackURL     string // where the gateway sends the payer back to, unless the invoice has its own
	AmountsInTomans bool   // sends the amounts in tomans; false means rials
	HTTPClient      *http.Client
}

// Discount is the option of the discount of the payment: the amount of
// the invoice is what the payer pays, after the discount.
type Discount gopay.Money

// Gateway returns the name of the gateway that takes the option.
func (Discount) Gateway() string { return Name }

// Items is the option of the items of the order, in the JSON array that
// the API of Digify takes.
type Items json.RawMessage

// Gateway returns the name of the gateway that takes the option.
func (Items) Gateway() string { return Name }

// MarshalJSON returns the items.
func (i Items) MarshalJSON() ([]byte, error) { return json.RawMessage(i).MarshalJSON() }

// Gateway is the gateway of Digify.
type Gateway struct {
	cfg  Config
	http httpx.Client
	now  func() time.Time
}

// New returns the gateway of Digify.
func New(cfg Config) (*Gateway, error) {
	if cfg.BaseURL == "" || cfg.APIKey == "" {
		return nil, errors.New("digify: the config needs a base URL and an api key")
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// amount returns the money in the unit of the config.
func (g *Gateway) amount(m gopay.Money) (int64, error) {
	if g.cfg.AmountsInTomans {
		return kit.Tomans(m)
	}
	return kit.Rials(m)
}

// call posts to the API, and decodes the answer into v and into fields.
// It fails with the refusal of the gateway unless the answer is a
// success.
func (g *Gateway) call(ctx context.Context, path string, body, v any) (map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+path, http.Header{"Authorization": {"Api-Key " + g.cfg.APIKey}}, body)
	if err != nil {
		return nil, err
	}
	if !resp.OK() {
		var a struct {
			NonFieldErrors []string `json:"non_field_errors"`
			Detail         string   `json:"detail"`
			Message        string   `json:"message"`
		}
		_ = resp.Decode(&a)
		message := cmp.Or(a.Detail, a.Message, "خطا در ارتباط با سرویس دیجیفای")
		if len(a.NonFieldErrors) > 0 {
			message = a.NonFieldErrors[0]
		}
		return nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: message}
	}
	var fields map[string]any
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	if err := resp.Decode(v); err != nil {
		return nil, err
	}
	return fields, nil
}

// Purchase creates the order of the payment, which Digify reserves for 20
// minutes, and sends the payer to pay it. The merchant ids of the order
// are the order id of the transaction. The invoice takes the options
// Discount and Items.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	final, err := g.amount(inv.Amount)
	if err != nil {
		return nil, err
	}
	var discount int64
	items := Items("[]")
	for _, o := range inv.Options {
		switch o := o.(type) {
		case Discount:
			if gopay.Money(o).Currency != inv.Amount.Currency {
				return nil, fmt.Errorf("%w: the discount is in another currency", gopay.ErrInvalidAmount)
			}
			if discount, err = g.amount(gopay.Money(o)); err != nil {
				return nil, err
			}
		case Items:
			items = o
		default:
			return nil, kit.UnsupportedOption(o)
		}
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	var a struct {
		OrderUUID     string `json:"order_uuid"`
		OrderStartURL string `json:"order_start_url"`
	}
	if _, err := g.call(ctx, "/orders/api/v1/create-order/", map[string]any{
		"merchant_unique_id":     tx.OrderID,
		"merchant_order_id":      tx.OrderID,
		"main_amount":            final + discount,
		"discount_amount":        discount,
		"loyalty_amount":         0,
		"tax_amount":             0,
		"final_amount":           final,
		"callback_url":           callback,
		"reservation_expired_at": g.now().Add(20 * time.Minute).Unix(),
		"items":                  items,
	}, &a); err != nil {
		return nil, err
	}
	if a.OrderUUID == "" || a.OrderStartURL == "" {
		return nil, errors.New("the answer of the gateway has no order")
	}
	tx.ID = a.OrderUUID
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: a.OrderStartURL}}, nil
}

// Verify confirms the payment of the order. The callback has the
// parameters order_uuid and merchant_order_id.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "order_uuid", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.SameID(params, "merchant_order_id", tx.OrderID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	final, err := g.amount(tx.Amount)
	if err != nil {
		return nil, err
	}
	var a struct {
		IsPaid        bool     `json:"is_paid"`
		Status        kit.Text `json:"status"`
		StatusDisplay string   `json:"status_display"`
	}
	fields, err := g.call(ctx, "/orders/api/v1/manager/"+url.PathEscape(tx.ID)+"/verify/", map[string]string{"merchant_unique_id": tx.OrderID}, &a)
	if err != nil {
		return nil, err
	}
	if !a.IsPaid || a.Status != "9" {
		return nil, &kit.Refusal{Code: a.Status.String(), Message: cmp.Or(a.StatusDisplay, "پرداخت تایید نشد"), Err: gopay.ErrNotPaid}
	}
	details := kit.Details(fields)
	if amount, err := strconv.ParseInt(details["final_amount"], 10, 64); err == nil && amount != final {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = cmp.Or(details["reference_code"], tx.ID)
	return &gopay.Receipt{Transaction: tx, Details: details}, nil
}
