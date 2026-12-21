package parspal_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/parspal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func newGateway(t *testing.T, cfg parspal.Config) (*parspal.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	if cfg.APIKey == "" && !cfg.Sandbox {
		cfg.APIKey = "K1"
	}
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	g, err := parspal.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := parspal.New(parspal.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, parspal.Config{})
	server.JSON("POST api.parspal.com/v1/payment/request", http.StatusOK,
		`{"status":"ACCEPTED","payment_id":"P1","link":"https://pay.parspal.com/P1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "order 42",
		Payer: gopay.Payer{Name: "Ali", Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: parspal.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://pay.parspal.com/P1" {
		t.Errorf("checkout = %+v", checkout)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"amount": float64(15000), "return_url": "https://shop.test/back", "order_id": "42", "description": "order 42",
		"payer": map[string]any{"name": "Ali", "mobile": "09121234567"},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("ApiKey") != "K1" {
		t.Errorf("request = %v with the api key %q\nwant %v", body, request.Header.Get("ApiKey"), wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, parspal.Config{})
	server.JSON("POST api.parspal.com/v1/payment/request", http.StatusOK,
		`{"status":"REJECTED","message":"the api key is not valid","error_code":11}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})

	if e := gatewaytest.Error(t, err, parspal.Name, gopay.OpPurchase); e.Code != "11" || e.Message != "the api key is not valid" {
		t.Errorf("error = %#v", e)
	}
}

func TestSandbox(t *testing.T) {
	g, server := newGateway(t, parspal.Config{Sandbox: true})
	server.JSON("POST sandbox.api.parspal.com/v1/payment/request", http.StatusOK,
		`{"status":"ACCEPTED","payment_id":"P1","link":"https://sandbox.parspal.com/P1"}`)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)}); err != nil {
		t.Fatal(err)
	}

	if key := server.Request(0).Header.Get("ApiKey"); key != "00000000aaaabbbbcccc000000000000" {
		t.Errorf("api key = %q, want the one of the sandbox", key)
	}
}

var tx = gopay.Transaction{Gateway: parspal.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, parspal.Config{})
	server.JSON("POST api.parspal.com/v1/payment/verify", http.StatusOK,
		`{"status":"SUCCESSFUL","id":"9","paid_amount":15000,"message":"ok"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"status": {"100"}, "receipt_number": {"R1"}, "payment_id": {"P1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Details["paid_amount"] != "15000" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"amount": float64(15000), "receipt_number": "R1"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"canceled", url.Values{"status": {"99"}}, "", gopay.ErrNotPaid},
		{"no receipt", url.Values{"status": {"100"}}, "", gopay.ErrMissingData},
		{"another payment", url.Values{"status": {"100"}, "receipt_number": {"R1"}, "payment_id": {"P2"}}, "", gopay.ErrMismatch},
		{"refused", url.Values{"status": {"100"}, "receipt_number": {"R1"}}, `{"status":"FAILED","message":"not paid"}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, parspal.Config{})
			if tt.body != "" {
				server.JSON("POST api.parspal.com/v1/payment/verify", http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, parspal.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(parspal.Gateway).Name(); got != parspal.Name {
		t.Errorf("Name() = %q, want %q", got, parspal.Name)
	}
}

var _ gopay.Gateway = (*parspal.Gateway)(nil)
