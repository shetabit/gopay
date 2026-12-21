// Package paypal is the gateway of PayPal, https://paypal.com, through the
// second version of its Orders API.
package paypal

import (
	"cmp"
	"context"
	"encoding/base64"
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
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "paypal"

// Config configures the gateway.
type Config struct {
	ClientID     string // required
	ClientSecret string // required
	Sandbox      bool   // pays in the sandbox of PayPal
	CallbackURL  string // where PayPal sends the payer back to, who paid or canceled, unless the invoice has its own
	HTTPClient   *http.Client
}

// Gateway is the gateway of PayPal. It keeps its access token until the
// token expires.
type Gateway struct {
	cfg      Config
	api      string
	checkout string
	http     httpx.Client
	token    oauth.Token
}

// New returns the gateway of PayPal.
func New(cfg Config) (*Gateway, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("paypal: the config needs a client id and a client secret")
	}
	g := &Gateway{cfg: cfg, api: "https://api-m.paypal.com", checkout: "https://www.paypal.com/checkoutnow?token=", http: httpx.Client{HTTP: cfg.HTTPClient}}
	if cfg.Sandbox {
		g.api, g.checkout = "https://api-m.sandbox.paypal.com", "https://www.sandbox.paypal.com/checkoutnow?token="
	}
	return g, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type amount struct {
	CurrencyCode string `json:"currency_code"`
	Value        string `json:"value"`
}

// value returns the money as PayPal takes it, which is in whole units for
// the currencies whose decimals PayPal does not take.
func value(m gopay.Money) (amount, error) {
	if err := kit.Positive(m); err != nil {
		return amount{}, err
	}
	a := amount{CurrencyCode: string(m.Currency), Value: m.Decimal()}
	if m.Currency == "HUF" || m.Currency == "TWD" {
		if m.Value%100 != 0 {
			return amount{}, fmt.Errorf("%w: PayPal takes %s in whole units", gopay.ErrInvalidAmount, m.Currency)
		}
		a.Value = strconv.FormatInt(m.Value/100, 10)
	}
	return a, nil
}

type purchaseUnit struct {
	CustomID    string `json:"custom_id,omitempty"`
	Description string `json:"description,omitempty"`
	Amount      amount `json:"amount"`
}

type applicationContext struct {
	ReturnURL          string `json:"return_url"`
	CancelURL          string `json:"cancel_url"`
	ShippingPreference string `json:"shipping_preference"`
}

type capture struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Amount amount `json:"amount"`
}

type order struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Links  []struct {
		Href string `json:"href"`
		Rel  string `json:"rel"`
	} `json:"links"`
	Payer struct {
		EmailAddress string `json:"email_address"`
		PayerID      string `json:"payer_id"`
	} `json:"payer"`
	PurchaseUnits []struct {
		Payments struct {
			Captures []capture `json:"captures"`
		} `json:"payments"`
	} `json:"purchase_units"`
}

// capture returns the capture of the order, if it has one.
func (o *order) capture() *capture {
	if len(o.PurchaseUnits) == 0 || len(o.PurchaseUnits[0].Payments.Captures) == 0 {
		return nil
	}
	return &o.PurchaseUnits[0].Payments.Captures[0]
}

// details returns the details of the order that are not empty.
func (o *order) details() map[string]string {
	details := map[string]string{"orderId": o.ID, "status": o.Status, "payerId": o.Payer.PayerID, "payerEmail": o.Payer.EmailAddress}
	if c := o.capture(); c != nil {
		details["captureStatus"] = c.Status
	}
	for name, value := range details {
		if value == "" {
			delete(details, name)
		}
	}
	return details
}

// Purchase creates the order of the payment, which PayPal captures at its
// verification, and sends the payer to approve it. The custom id of the
// order is the order id of the transaction, and the amount is in its own
// currency.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	a, err := value(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	var o order
	if err := g.call(ctx, http.MethodPost, "/v2/checkout/orders", struct {
		Intent             string             `json:"intent"`
		PurchaseUnits      []purchaseUnit     `json:"purchase_units"`
		ApplicationContext applicationContext `json:"application_context"`
	}{
		Intent:             "CAPTURE",
		PurchaseUnits:      []purchaseUnit{{CustomID: tx.OrderID, Description: inv.Description, Amount: a}},
		ApplicationContext: applicationContext{ReturnURL: callback, CancelURL: callback, ShippingPreference: "NO_SHIPPING"},
	}, &o); err != nil {
		return nil, err
	}
	if o.ID == "" {
		return nil, errors.New("the answer of the gateway has no order id")
	}
	tx.ID = o.ID
	redirect := g.checkout + url.QueryEscape(o.ID)
	for _, link := range o.Links {
		if link.Rel == "approve" || link.Rel == "payer-action" {
			redirect = link.Href
		}
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: redirect}}, nil
}

// Verify captures the approved order. The callback has the parameter
// token, the id of the order. The reference id of the receipt is the id of
// the capture, which refunds need. An order captured before fails with
// gopay.ErrAlreadyVerified along with its receipt, and a capture that
// PayPal holds with gopay.ErrPending.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	path := "/v2/checkout/orders/" + url.PathEscape(tx.ID)
	var o order
	var verifiedBefore error
	err := g.call(ctx, http.MethodPost, path+"/capture", struct{}{}, &o)
	var refusal *kit.Refusal
	switch {
	case errors.As(err, &refusal) && refusal.Code == "ORDER_ALREADY_CAPTURED":
		verifiedBefore = &kit.Refusal{Code: refusal.Code, Message: "the order was captured before", Err: gopay.ErrAlreadyVerified}
		if err := g.call(ctx, http.MethodGet, path, nil, &o); err != nil {
			return nil, err
		}
	case errors.As(err, &refusal) && refusal.Code == "ORDER_NOT_APPROVED":
		refusal.Err = gopay.ErrNotPaid
		return nil, refusal
	case err != nil:
		return nil, err
	}
	c := o.capture()
	switch {
	case c == nil:
		return nil, errors.New("the order has no capture")
	case c.Status == "PENDING":
		return nil, &kit.Refusal{Message: "PayPal holds the capture", Err: gopay.ErrPending}
	case c.Status != "COMPLETED":
		return nil, &kit.Refusal{Message: "the capture is " + strings.ToLower(c.Status), Err: gopay.ErrNotPaid}
	}
	if want, _ := value(tx.Amount); c.Amount != want {
		return nil, &kit.Refusal{Message: "the capture is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = c.ID
	return &gopay.Receipt{Transaction: tx, Details: o.details()}, verifiedBefore
}

// Inquire tells the status of the order.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var o order
	if err := g.call(ctx, http.MethodGet, "/v2/checkout/orders/"+url.PathEscape(tx.ID), nil, &o); err != nil {
		return nil, err
	}
	return &gopay.Inquiry{Gateway: Name, Status: status(&o), Details: o.details()}, nil
}

func status(o *order) gopay.Status {
	switch o.Status {
	case "CREATED", "SAVED", "PAYER_ACTION_REQUIRED":
		return gopay.StatusPending
	case "APPROVED":
		return gopay.StatusPaid
	case "VOIDED":
		return gopay.StatusCanceled
	case "COMPLETED":
		c := o.capture()
		if c == nil {
			return gopay.StatusSettled
		}
		switch c.Status {
		case "COMPLETED", "PARTIALLY_REFUNDED":
			return gopay.StatusSettled
		case "PENDING":
			return gopay.StatusPending
		case "REFUNDED":
			return gopay.StatusRefunded
		case "DECLINED", "FAILED":
			return gopay.StatusFailed
		}
	}
	return gopay.StatusUnknown
}

// Refund refunds the whole capture, which needs its ReferenceID.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx, nil)
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

// RefundPartially refunds a part of the capture, which needs its
// ReferenceID. The part is in the currency of the transaction.
func (g *Gateway) RefundPartially(ctx context.Context, tx gopay.Transaction, part gopay.Money) (*gopay.Receipt, error) {
	receipt, err := func() (*gopay.Receipt, error) {
		if part.Currency != tx.Amount.Currency || part.Value > tx.Amount.Value {
			return nil, fmt.Errorf("%w: %v is not a part of %v", gopay.ErrInvalidAmount, part, tx.Amount)
		}
		a, err := value(part)
		if err != nil {
			return nil, err
		}
		return g.refund(ctx, tx, &a)
	}()
	return receipt, kit.Wrap(Name, gopay.OpRefundPartially, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction, part *amount) (*gopay.Receipt, error) {
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the transaction has no capture id", gopay.ErrMissingData)
	}
	body := map[string]any{}
	if part != nil {
		body["amount"] = part
	}
	var r struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := g.call(ctx, http.MethodPost, "/v2/payments/captures/"+url.PathEscape(tx.ReferenceID)+"/refund", body, &r); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{"refundId": r.ID, "refundStatus": r.Status}}, nil
}

// fetch gets an access token with the client credentials.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	credentials := base64.StdEncoding.EncodeToString([]byte(g.cfg.ClientID + ":" + g.cfg.ClientSecret))
	resp, err := g.http.Form(ctx, http.MethodPost, g.api+"/v1/oauth2/token", http.Header{"Authorization": {"Basic " + credentials}},
		url.Values{"grant_type": {"client_credentials"}})
	if err != nil {
		return "", 0, err
	}
	var a struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int64  `json:"expires_in"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := resp.Decode(&a); err != nil {
		return "", 0, err
	}
	if !resp.OK() || a.AccessToken == "" {
		return "", 0, &kit.Refusal{Code: cmp.Or(a.Error, strconv.Itoa(resp.Status)), Message: cmp.Or(a.ErrorDescription, "PayPal gave no access token")}
	}
	return a.AccessToken, time.Duration(a.ExpiresIn) * time.Second, nil
}

// call calls the API with the access token, and decodes its answer into
// v. It fails with the refusal of PayPal unless the answer is a success.
func (g *Gateway) call(ctx context.Context, method, path string, body, v any) error {
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		return g.http.JSON(ctx, method, g.api+path, http.Header{"Authorization": {"Bearer " + token}}, body)
	})
	if err != nil {
		return err
	}
	if !resp.OK() {
		var f struct {
			Name    string `json:"name"`
			Message string `json:"message"`
			Details []struct {
				Issue       string `json:"issue"`
				Description string `json:"description"`
			} `json:"details"`
		}
		if resp.Decode(&f) != nil || f.Name == "" && len(f.Details) == 0 {
			return &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: resp.Text()}
		}
		if len(f.Details) > 0 {
			return &kit.Refusal{Code: f.Details[0].Issue, Message: cmp.Or(f.Details[0].Description, f.Message)}
		}
		return &kit.Refusal{Code: f.Name, Message: f.Message}
	}
	return resp.Decode(v)
}
