package stripe_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/stripe"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	sessionsURL = "POST api.stripe.com/v1/checkout/sessions"
	sessionURL  = "GET api.stripe.com/v1/checkout/sessions/cs_1"
	expireURL   = "POST api.stripe.com/v1/checkout/sessions/cs_1/expire"
	refundsURL  = "POST api.stripe.com/v1/refunds"
)

func newGateway(t *testing.T, cfg stripe.Config) (*stripe.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	cfg.SecretKey = "sk_test_1"
	cfg.CallbackURL = "https://shop.test/back?order=42"
	cfg.HTTPClient = server.Client()
	g, err := stripe.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheSecretKey(t *testing.T) {
	if _, err := stripe.New(stripe.Config{}); err == nil {
		t.Error("New without a secret key: no error")
	}
}

var dollars = gopay.Money{Value: 2550, Currency: gopay.USD}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, stripe.Config{})
	server.JSON(sessionsURL, http.StatusOK, `{"id":"cs_1","url":"https://checkout.stripe.com/c/pay/cs_1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: dollars, OrderID: "42", Description: "order 42", Payer: gopay.Payer{Email: "payer@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: stripe.Name, ID: "cs_1", OrderID: "42", Amount: dollars}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://checkout.stripe.com/c/pay/cs_1" {
		t.Errorf("checkout = %+v", checkout)
	}
	request := server.Request(0)
	wantForm := url.Values{
		"mode":                                          {"payment"},
		"success_url":                                   {"https://shop.test/back?order=42&session_id={CHECKOUT_SESSION_ID}"},
		"cancel_url":                                    {"https://shop.test/back?order=42&session_id={CHECKOUT_SESSION_ID}"},
		"client_reference_id":                           {"42"},
		"metadata[order_id]":                            {"42"},
		"customer_email":                                {"payer@example.com"},
		"payment_intent_data[description]":              {"order 42"},
		"line_items[0][price_data][currency]":           {"usd"},
		"line_items[0][price_data][unit_amount]":        {"2550"},
		"line_items[0][price_data][product_data][name]": {"order 42"},
		"line_items[0][quantity]":                       {"1"},
	}
	if form := request.Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("form = %v\nwant %v", form, wantForm)
	}
	if got := request.Header.Get("Authorization"); got != "Bearer sk_test_1" {
		t.Errorf("Authorization = %q", got)
	}
}

func TestPurchaseOfItems(t *testing.T) {
	g, server := newGateway(t, stripe.Config{CancelURL: "https://shop.test/cart", PaymentMethodTypes: []string{"card", "ideal"}})
	server.JSON(sessionsURL, http.StatusOK, `{"id":"cs_1","url":"https://checkout.stripe.com/c/pay/cs_1"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars, OrderID: "42", Items: []gopay.Item{
		{Name: "a book", Quantity: 2, Price: gopay.Money{Value: 1000, Currency: gopay.USD}},
		{Name: "a pen", Price: gopay.Money{Value: 550, Currency: gopay.USD}},
	}})
	if err != nil {
		t.Fatal(err)
	}

	form := server.Request(0).Form(t)
	for name, want := range map[string]string{
		"cancel_url":                                    "https://shop.test/cart",
		"payment_method_types[0]":                       "card",
		"payment_method_types[1]":                       "ideal",
		"line_items[0][price_data][unit_amount]":        "1000",
		"line_items[0][price_data][product_data][name]": "a book",
		"line_items[0][quantity]":                       "2",
		"line_items[1][price_data][unit_amount]":        "550",
		"line_items[1][quantity]":                       "1",
	} {
		if got := form.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestPurchaseRefusesItemsOfAnotherAmount(t *testing.T) {
	g, _ := newGateway(t, stripe.Config{})

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars, Items: []gopay.Item{
		{Name: "a book", Price: gopay.Money{Value: 1000, Currency: gopay.USD}},
	}})

	if !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("error = %v, want ErrInvalidAmount", err)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, stripe.Config{})
	server.JSON(sessionsURL, http.StatusUnauthorized, `{"error":{"type":"invalid_request_error","message":"Invalid API Key provided"}}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars})

	if e := gatewaytest.Error(t, err, stripe.Name, gopay.OpPurchase); e.Code != "invalid_request_error" || e.Message != "Invalid API Key provided" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: stripe.Name, ID: "cs_1", OrderID: "42", Amount: dollars}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, stripe.Config{})
	server.JSON(sessionURL, http.StatusOK, `{"id":"cs_1","status":"complete","payment_status":"paid",
		"amount_total":2550,"currency":"usd","payment_intent":"pi_1","customer_details":{"email":"payer@example.com"}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"session_id": {"cs_1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "pi_1" || receipt.Details["payment_status"] != "paid" || receipt.Details["email"] != "payer@example.com" {
		t.Errorf("receipt = %+v", receipt)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"another session", url.Values{"session_id": {"cs_2"}}, "", gopay.ErrMismatch},
		{"canceled", nil, `{"id":"cs_1","status":"open","payment_status":"unpaid"}`, gopay.ErrNotPaid},
		{"expired", nil, `{"id":"cs_1","status":"expired","payment_status":"unpaid"}`, gopay.ErrNotPaid},
		{"processing", nil, `{"id":"cs_1","status":"complete","payment_status":"unpaid"}`, gopay.ErrPending},
		{"another amount", nil, `{"id":"cs_1","status":"complete","payment_status":"paid","amount_total":100,"currency":"usd"}`, gopay.ErrMismatch},
		{"another currency", nil, `{"id":"cs_1","status":"complete","payment_status":"paid","amount_total":2550,"currency":"eur"}`, gopay.ErrMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, stripe.Config{})
			if tt.body != "" {
				server.JSON(sessionURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, stripe.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestInquire(t *testing.T) {
	for _, tt := range []struct {
		status, paymentStatus string
		want                  gopay.Status
	}{
		{"open", "unpaid", gopay.StatusPending},
		{"complete", "unpaid", gopay.StatusPending},
		{"complete", "paid", gopay.StatusPaid},
		{"complete", "no_payment_required", gopay.StatusPaid},
		{"expired", "unpaid", gopay.StatusFailed},
		{"other", "unpaid", gopay.StatusUnknown},
	} {
		g, server := newGateway(t, stripe.Config{})
		server.JSON(sessionURL, http.StatusOK, `{"id":"cs_1","status":"`+tt.status+`","payment_status":"`+tt.paymentStatus+`"}`)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != tt.want || inquiry.Details["status"] != tt.status {
			t.Errorf("inquiry of %s and %s = %+v, want %s", tt.status, tt.paymentStatus, inquiry, tt.want)
		}
	}
}

func TestRefund(t *testing.T) {
	paid := tx
	paid.ReferenceID = "pi_1"
	g, server := newGateway(t, stripe.Config{})
	server.JSON(refundsURL, http.StatusOK, `{"id":"re_1","status":"succeeded","amount":2550}`)

	receipt, err := g.Refund(context.Background(), paid)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Transaction != paid || receipt.Details["refund"] != "re_1" || receipt.Details["status"] != "succeeded" {
		t.Errorf("receipt = %+v", receipt)
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, url.Values{"payment_intent": {"pi_1"}, "metadata[order_id]": {"42"}}) {
		t.Errorf("form = %v", form)
	}
}

func TestRefundPartially(t *testing.T) {
	paid := tx
	paid.ReferenceID = "pi_1"
	g, server := newGateway(t, stripe.Config{})
	server.JSON(refundsURL, http.StatusOK, `{"id":"re_1","status":"pending","amount":500}`)

	receipt, err := g.RefundPartially(context.Background(), paid, gopay.Money{Value: 500, Currency: gopay.USD})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Details["status"] != "pending" || server.Request(0).Form(t).Get("amount") != "500" {
		t.Errorf("receipt = %+v, form = %v", receipt, server.Request(0).Form(t))
	}
	for _, amount := range []gopay.Money{{Value: 500, Currency: gopay.EUR}, {Value: 3000, Currency: gopay.USD}, {Currency: gopay.USD}} {
		_, err := g.RefundPartially(context.Background(), paid, amount)
		if e := gatewaytest.Error(t, err, stripe.Name, gopay.OpRefundPartially); !errors.Is(e, gopay.ErrInvalidAmount) {
			t.Errorf("refund of %v: error %v, want ErrInvalidAmount", amount, err)
		}
	}
}

func TestRefundFails(t *testing.T) {
	g, server := newGateway(t, stripe.Config{})
	if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("refund without a payment intent: error %v, want ErrMissingData", err)
	}

	paid := tx
	paid.ReferenceID = "pi_1"
	server.JSON(refundsURL, http.StatusOK, `{"id":"re_1","status":"failed","failure_reason":"expired_or_canceled_card"}`)
	_, err := g.Refund(context.Background(), paid)
	if e := gatewaytest.Error(t, err, stripe.Name, gopay.OpRefund); e.Code != "expired_or_canceled_card" {
		t.Errorf("error = %#v", e)
	}
}

func TestCancel(t *testing.T) {
	g, server := newGateway(t, stripe.Config{})
	server.JSON(expireURL, http.StatusOK, `{"id":"cs_1","status":"expired"}`)

	receipt, err := g.Cancel(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Details["status"] != "expired" {
		t.Errorf("receipt = %+v", receipt)
	}
}

func TestName(t *testing.T) {
	if got := new(stripe.Gateway).Name(); got != stripe.Name {
		t.Errorf("Name() = %q, want %q", got, stripe.Name)
	}
}

var (
	_ gopay.Gateway         = (*stripe.Gateway)(nil)
	_ gopay.Inquirer        = (*stripe.Gateway)(nil)
	_ gopay.Refunder        = (*stripe.Gateway)(nil)
	_ gopay.PartialRefunder = (*stripe.Gateway)(nil)
	_ gopay.Canceler        = (*stripe.Gateway)(nil)
)
