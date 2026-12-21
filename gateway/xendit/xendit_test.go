package xendit_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/xendit"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	invoicesURL = "POST api.xendit.co/v2/invoices"
	invoiceURL  = "GET api.xendit.co/v2/invoices/inv_1"
	expireURL   = "POST api.xendit.co/invoices/inv_1/expire!"
)

func newGateway(t *testing.T, cfg xendit.Config) (*xendit.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	cfg.SecretKey = "xnd_1"
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	g, err := xendit.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheSecretKey(t *testing.T) {
	if _, err := xendit.New(xendit.Config{}); err == nil {
		t.Error("New without a secret key: no error")
	}
}

func rupiahs(n int64) gopay.Money { return gopay.Money{Value: n * 100, Currency: "IDR"} }

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, xendit.Config{})
	server.JSON(invoicesURL, http.StatusOK, `{"id":"inv_1","invoice_url":"https://checkout.xendit.co/web/inv_1","status":"PENDING"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: rupiahs(100000), OrderID: "42",
		Payer: gopay.Payer{Name: "Budi", Email: "budi@example.com", Mobile: "+628123456789"},
		Items: []gopay.Item{{Name: "a book", Quantity: 2, Price: rupiahs(50000), Category: "books"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: xendit.Name, ID: "inv_1", OrderID: "42", Amount: rupiahs(100000)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://checkout.xendit.co/web/inv_1" {
		t.Errorf("checkout = %+v", checkout)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"external_id": "42", "amount": float64(100000), "currency": "IDR", "description": "Payment via Xendit",
		"invoice_duration": float64(86400), "payer_email": "budi@example.com",
		"customer":             map[string]any{"given_names": "Budi", "email": "budi@example.com", "mobile_number": "+628123456789"},
		"success_redirect_url": "https://shop.test/back", "failure_redirect_url": "https://shop.test/back",
		"items":    []any{map[string]any{"name": "a book", "quantity": float64(2), "price": float64(50000), "category": "books"}},
		"metadata": map[string]any{"order_id": "42"},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
	if got := request.Header.Get("Authorization"); got != "Basic "+base64.StdEncoding.EncodeToString([]byte("xnd_1:")) {
		t.Errorf("Authorization = %q", got)
	}
}

func TestPurchaseWithTheConfig(t *testing.T) {
	g, server := newGateway(t, xendit.Config{
		FailureURL: "https://shop.test/failed", InvoiceDuration: time.Hour, PaymentMethods: []string{"QRIS"},
		Description: "a payment of the shop",
	})
	server.JSON(invoicesURL, http.StatusOK, `{"id":"inv_1","invoice_url":"https://checkout.xendit.co/web/inv_1"}`)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Money{Value: 1050, Currency: gopay.USD}}); err != nil {
		t.Fatal(err)
	}

	body := server.Request(0).JSON(t)
	for name, want := range map[string]any{
		"failure_redirect_url": "https://shop.test/failed", "invoice_duration": float64(3600),
		"payment_methods": []any{"QRIS"}, "description": "a payment of the shop", "amount": 10.5,
	} {
		if !reflect.DeepEqual(body[name], want) {
			t.Errorf("%s = %v, want %v", name, body[name], want)
		}
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, xendit.Config{})
	server.JSON(invoicesURL, http.StatusBadRequest, `{"error_code":"API_VALIDATION_ERROR","message":"amount must be a number"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: rupiahs(1000)})

	if e := gatewaytest.Error(t, err, xendit.Name, gopay.OpPurchase); e.Code != "API_VALIDATION_ERROR" || e.Message != "amount must be a number" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: xendit.Name, ID: "inv_1", OrderID: "42", Amount: rupiahs(100000)}

func TestVerify(t *testing.T) {
	for _, status := range []string{"PAID", "SETTLED"} {
		g, server := newGateway(t, xendit.Config{})
		server.JSON(invoiceURL, http.StatusOK, `{"id":"inv_1","external_id":"42","status":"`+status+`","amount":100000,
			"currency":"IDR","payment_id":"pay_1","payment_method":"EWALLET","payment_channel":"OVO","paid_at":"2026-01-01T10:00:00.000Z"}`)

		receipt, err := g.Verify(context.Background(), tx, url.Values{"id": {"inv_1"}})
		if err != nil {
			t.Fatal(err)
		}

		if receipt.ReferenceID != "pay_1" || receipt.Details["payment_channel"] != "OVO" || receipt.Details["status"] != status {
			t.Errorf("receipt = %+v", receipt)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"another invoice", url.Values{"id": {"inv_2"}}, "", gopay.ErrMismatch},
		{"pending", nil, `{"id":"inv_1","status":"PENDING","amount":100000,"currency":"IDR"}`, gopay.ErrPending},
		{"expired", nil, `{"id":"inv_1","status":"EXPIRED","amount":100000,"currency":"IDR"}`, gopay.ErrNotPaid},
		{"another amount", nil, `{"id":"inv_1","status":"PAID","amount":50000,"currency":"IDR"}`, gopay.ErrMismatch},
		{"another currency", nil, `{"id":"inv_1","status":"PAID","amount":100000,"currency":"PHP"}`, gopay.ErrMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, xendit.Config{})
			if tt.body != "" {
				server.JSON(invoiceURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, xendit.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"PENDING": gopay.StatusPending, "PAID": gopay.StatusPaid, "SETTLED": gopay.StatusSettled,
		"EXPIRED": gopay.StatusFailed, "OTHER": gopay.StatusUnknown,
	} {
		g, server := newGateway(t, xendit.Config{})
		server.JSON(invoiceURL, http.StatusOK, `{"id":"inv_1","status":"`+status+`","amount":100000,"currency":"IDR"}`)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want || inquiry.Details["status"] != status {
			t.Errorf("inquiry of %s = %+v, want %s", status, inquiry, want)
		}
	}
}

func TestCancel(t *testing.T) {
	g, server := newGateway(t, xendit.Config{})
	server.JSON(expireURL, http.StatusOK, `{"id":"inv_1","status":"EXPIRED","amount":100000,"currency":"IDR"}`)

	receipt, err := g.Cancel(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Details["status"] != "EXPIRED" {
		t.Errorf("receipt = %+v", receipt)
	}
}

func TestName(t *testing.T) {
	if got := new(xendit.Gateway).Name(); got != xendit.Name {
		t.Errorf("Name() = %q, want %q", got, xendit.Name)
	}
}

var (
	_ gopay.Gateway  = (*xendit.Gateway)(nil)
	_ gopay.Inquirer = (*xendit.Gateway)(nil)
	_ gopay.Canceler = (*xendit.Gateway)(nil)
)
