package shepa_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/shepa"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func newGateway(t *testing.T, cfg shepa.Config) (*shepa.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	if cfg.APIKey == "" && !cfg.Sandbox {
		cfg.APIKey = "K1"
	}
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	g, err := shepa.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := shepa.New(shepa.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, shepa.Config{})
	server.JSON("POST merchant.shepa.com/api/v1/token", http.StatusOK,
		`{"success":true,"result":{"token":"T1","url":"https://merchant.shepa.com/v1/T1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42",
		Payer: gopay.Payer{Mobile: "09121234567", Email: "payer@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: shepa.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://merchant.shepa.com/v1/T1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantForm := url.Values{
		"api": {"K1"}, "amount": {"15000"}, "callback": {"https://shop.test/back"},
		"mobile": {"09121234567"}, "email": {"payer@example.com"},
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("form = %v\nwant %v", form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	for _, body := range []string{`{"success":false,"errors":["amount is too low","api key is wrong"]}`, `{"success":true}`} {
		g, server := newGateway(t, shepa.Config{})
		server.JSON("POST merchant.shepa.com/api/v1/token", http.StatusOK, body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})

		e := gatewaytest.Error(t, err, shepa.Name, gopay.OpPurchase)
		if body[11] == 'f' && e.Message != "amount is too low, api key is wrong" {
			t.Errorf("error = %#v, want the errors of the gateway", e)
		}
	}
}

func TestSandbox(t *testing.T) {
	g, server := newGateway(t, shepa.Config{Sandbox: true})
	server.JSON("POST sandbox.shepa.com/api/v1/token", http.StatusOK, `{"success":true,"result":{"token":"T1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})
	if err != nil {
		t.Fatal(err)
	}

	if checkout.Redirect.URL != "https://sandbox.shepa.com/v1/T1" || server.Request(0).Form(t).Get("api") != "sandbox" {
		t.Errorf("checkout = %+v", checkout)
	}
}

var tx = gopay.Transaction{Gateway: shepa.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, shepa.Config{})
	server.JSON("POST merchant.shepa.com/api/v1/verify", http.StatusOK, `{"success":true,"result":{"refid":"R1",
		"transaction_id":"9","amount":15000,"card_pan":"603799******7890","date":"2026-01-01 10:00:00"}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"status": {"success"}, "token": {"T1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Card != "603799******7890" || receipt.Details["transaction_id"] != "9" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"api": "K1", "token": "T1", "amount": float64(15000)}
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
		{"canceled", url.Values{"status": {"cancel"}}, "", gopay.ErrNotPaid},
		{"another token", url.Values{"status": {"success"}, "token": {"T2"}}, "", gopay.ErrMismatch},
		{"another amount", url.Values{"status": {"success"}}, `{"success":true,"result":{"refid":"R1","amount":1000}}`, gopay.ErrMismatch},
		{"refused", url.Values{"status": {"success"}}, `{"success":false,"error":["token is not valid"]}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, shepa.Config{})
			if tt.body != "" {
				server.JSON("POST merchant.shepa.com/api/v1/verify", http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, shepa.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(shepa.Gateway).Name(); got != shepa.Name {
		t.Errorf("Name() = %q, want %q", got, shepa.Name)
	}
}

var _ gopay.Gateway = (*shepa.Gateway)(nil)
