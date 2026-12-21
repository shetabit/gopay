// Package stripe is the gateway of Stripe, https://stripe.com, through its
// hosted checkout.
package stripe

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
)

// Name is the name of the gateway.
const Name = "stripe"

const apiURL = "https://api.stripe.com/v1/"

// Config configures the gateway.
type Config struct {
	SecretKey   string // required
	CallbackURL string // where Stripe sends the payer back to, unless the invoice has its own
	CancelURL   string // where Stripe sends the payer who cancels; empty means the callback URL
	// PaymentMethodTypes are the payment methods of the checkout, such as
	// card. Nil lets Stripe offer those of the dashboard.
	PaymentMethodTypes []string
	HTTPClient         *http.Client
}

// Gateway is the gateway of Stripe.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Stripe.
func New(cfg Config) (*Gateway, error) {
	if cfg.SecretKey == "" {
		return nil, errors.New("stripe: the config has no secret key")
	}
	return &Gateway{
		cfg:    cfg,
		header: http.Header{"Authorization": {"Bearer " + cfg.SecretKey}},
		http:   httpx.Client{HTTP: cfg.HTTPClient},
	}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type session struct {
	ID              string   `json:"id"`
	URL             string   `json:"url"`
	Status          string   `json:"status"`
	PaymentStatus   string   `json:"payment_status"`
	AmountTotal     kit.Text `json:"amount_total"`
	Currency        string   `json:"currency"`
	PaymentIntent   string   `json:"payment_intent"`
	CustomerDetails struct {
		Email string `json:"email"`
	} `json:"customer_details"`
}

func (s *session) details() map[string]string {
	details := map[string]string{
		"session":        s.ID,
		"status":         s.Status,
		"payment_status": s.PaymentStatus,
		"payment_intent": s.PaymentIntent,
		"amount_total":   s.AmountTotal.String(),
		"currency":       s.Currency,
		"email":          s.CustomerDetails.Email,
	}
	for name, value := range details {
		if value == "" {
			delete(details, name)
		}
	}
	return details
}

// Purchase opens a checkout session and sends the payer to it. The items of
// the invoice are the line items of the session.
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
	if len(items) == 0 {
		items = []gopay.Item{{Name: cmp.Or(inv.Description, "Order "+tx.OrderID), Quantity: 1, Price: inv.Amount}}
	}
	success := withSessionID(callback)
	form := url.Values{
		"mode":                {"payment"},
		"success_url":         {success},
		"cancel_url":          {success},
		"client_reference_id": {tx.OrderID},
		"metadata[order_id]":  {tx.OrderID},
	}
	if g.cfg.CancelURL != "" {
		form.Set("cancel_url", g.cfg.CancelURL)
	}
	if inv.Payer.Email != "" {
		form.Set("customer_email", inv.Payer.Email)
	}
	if inv.Description != "" {
		form.Set("payment_intent_data[description]", inv.Description)
	}
	for i, method := range g.cfg.PaymentMethodTypes {
		form.Set(fmt.Sprintf("payment_method_types[%d]", i), method)
	}
	currency := strings.ToLower(string(inv.Amount.Currency))
	for i, item := range items {
		prefix := fmt.Sprintf("line_items[%d]", i)
		form.Set(prefix+"[price_data][currency]", currency)
		form.Set(prefix+"[price_data][unit_amount]", strconv.FormatInt(item.Price.Value, 10))
		form.Set(prefix+"[price_data][product_data][name]", item.Name)
		form.Set(prefix+"[quantity]", strconv.Itoa(item.Quantity))
	}
	var s session
	if err := g.call(ctx, http.MethodPost, "checkout/sessions", form, &s); err != nil {
		return nil, err
	}
	if s.ID == "" || s.URL == "" {
		return nil, errors.New("the answer of the gateway has no session id or url")
	}
	tx.ID = s.ID
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: s.URL}}, nil
}

// withSessionID adds the template of the session id of Stripe to the query
// of callback.
func withSessionID(callback string) string {
	separator := "?"
	if strings.Contains(callback, "?") {
		separator = "&"
	}
	return callback + separator + "session_id={CHECKOUT_SESSION_ID}"
}

// Verify confirms the payment. The callback has the parameter session_id.
//
// It fails with gopay.ErrPending for a payment that is still processing,
// such as a bank debit.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "session_id", tx.ID); err != nil {
		return nil, err
	}
	s, err := g.session(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch {
	case s.PaymentStatus != "paid" && s.PaymentStatus != "no_payment_required" && s.Status == "complete":
		return nil, &kit.Refusal{Code: s.PaymentStatus, Message: "the payment is processing", Err: gopay.ErrPending}
	case s.PaymentStatus != "paid" && s.PaymentStatus != "no_payment_required":
		return nil, &kit.Refusal{Code: s.Status, Message: "the payer did not pay", Err: gopay.ErrNotPaid}
	case s.AmountTotal.String() != strconv.FormatInt(tx.Amount.Value, 10) || !strings.EqualFold(s.Currency, string(tx.Amount.Currency)):
		return nil, &kit.Refusal{Message: "the session is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = cmp.Or(s.PaymentIntent, s.ID)
	return &gopay.Receipt{Transaction: tx, Details: s.details()}, nil
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	inquiry, err := g.inquire(ctx, tx)
	return inquiry, kit.Wrap(Name, gopay.OpInquire, err)
}

func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	s, err := g.session(ctx, tx)
	if err != nil {
		return nil, err
	}
	status := gopay.StatusUnknown
	switch {
	case s.Status == "open", s.Status == "complete" && s.PaymentStatus == "unpaid":
		status = gopay.StatusPending
	case s.Status == "complete":
		status = gopay.StatusPaid
	case s.Status == "expired":
		status = gopay.StatusFailed
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: s.details()}, nil
}

func (g *Gateway) session(ctx context.Context, tx gopay.Transaction) (*session, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var s session
	if err := g.call(ctx, http.MethodGet, "checkout/sessions/"+url.PathEscape(tx.ID), nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Refund gives the payer back the whole amount of the payment. It needs the
// reference of the payment, its payment intent, from Verify.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx, gopay.Money{})
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

// RefundPartially gives the payer back a part of the amount of the payment.
// Stripe takes more than one partial refund of a payment.
func (g *Gateway) RefundPartially(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	if amount.Currency != tx.Amount.Currency || amount.Value <= 0 || amount.Value > tx.Amount.Value {
		err := fmt.Errorf("%w: %s is no part of %s", gopay.ErrInvalidAmount, amount, tx.Amount)
		return nil, kit.Wrap(Name, gopay.OpRefundPartially, err)
	}
	receipt, err := g.refund(ctx, tx, amount)
	return receipt, kit.Wrap(Name, gopay.OpRefundPartially, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the transaction has no payment intent", gopay.ErrMissingData)
	}
	form := url.Values{"payment_intent": {tx.ReferenceID}, "metadata[order_id]": {tx.OrderID}}
	if amount.Value > 0 {
		form.Set("amount", strconv.FormatInt(amount.Value, 10))
	}
	var refund struct {
		ID            string   `json:"id"`
		Status        string   `json:"status"`
		Amount        kit.Text `json:"amount"`
		FailureReason string   `json:"failure_reason"`
	}
	if err := g.call(ctx, http.MethodPost, "refunds", form, &refund); err != nil {
		return nil, err
	}
	if refund.Status == "failed" || refund.Status == "canceled" {
		return nil, &kit.Refusal{Code: cmp.Or(refund.FailureReason, refund.Status), Message: "the refund " + refund.Status}
	}
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{
		"refund": refund.ID, "status": refund.Status, "amount": refund.Amount.String(),
	}}, nil
}

// Cancel expires the checkout session, so that the payer can no longer pay
// it. It fails for a session that is complete.
func (g *Gateway) Cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.cancel(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpCancel, err)
}

func (g *Gateway) cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var s session
	if err := g.call(ctx, http.MethodPost, "checkout/sessions/"+url.PathEscape(tx.ID)+"/expire", url.Values{}, &s); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: s.details()}, nil
}

// call calls the API, and fails with the error of Stripe if it answers with
// one.
func (g *Gateway) call(ctx context.Context, method, path string, form url.Values, v any) error {
	var (
		resp *httpx.Response
		err  error
	)
	if form == nil {
		resp, err = g.http.Do(ctx, method, apiURL+path, g.header, nil)
	} else {
		resp, err = g.http.Form(ctx, method, apiURL+path, g.header, form)
	}
	if err != nil {
		return err
	}
	if !resp.OK() {
		var e struct {
			Error struct {
				Type    string `json:"type"`
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := resp.Decode(&e); err != nil {
			return err
		}
		return &kit.Refusal{Code: cmp.Or(e.Error.Code, e.Error.Type), Message: e.Error.Message}
	}
	return resp.Decode(v)
}
