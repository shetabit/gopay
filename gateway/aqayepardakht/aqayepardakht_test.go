package aqayepardakht_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/aqayepardakht"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	createURL = "POST panel.aqayepardakht.ir/api/v2/create"
	verifyURL = "POST panel.aqayepardakht.ir/api/v2/verify"
)

func newGateway(t *testing.T, cfg aqayepardakht.Config) (*aqayepardakht.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	if !cfg.Sandbox {
		cfg.Pin = "P1"
	}
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	g, err := aqayepardakht.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsThePin(t *testing.T) {
	if _, err := aqayepardakht.New(aqayepardakht.Config{}); err == nil {
		t.Error("New without a pin: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, aqayepardakht.Config{})
	server.JSON(createURL, http.StatusOK, `{"status":"success","transid":"T1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "order 42",
		Payer: gopay.Payer{Mobile: "09121234567", Email: "payer@example.com", Cards: []string{"6037991234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: aqayepardakht.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://panel.aqayepardakht.ir/startpay/T1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantBody := map[string]any{
		"pin": "P1", "amount": float64(1500), "callback": "https://shop.test/back", "invoice_id": "42",
		"mobile": "09121234567", "email": "payer@example.com", "card_number": "6037991234567890", "description": "order 42",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, aqayepardakht.Config{})
	server.JSON(createURL, http.StatusOK, `{"status":"error","code":"-6"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, aqayepardakht.Name, gopay.OpPurchase); e.Code != "-6" || e.Message != "کد پین وارد شده اشتباه است." {
		t.Errorf("error = %#v", e)
	}
}

func TestSandboxUsesItsPinThroughout(t *testing.T) {
	g, server := newGateway(t, aqayepardakht.Config{Sandbox: true})
	server.JSON(createURL, http.StatusOK, `{"status":"success","transid":"T1"}`)
	server.JSON(verifyURL, http.StatusOK, `{"status":"success","code":"1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(context.Background(), checkout.Transaction, url.Values{"tracking_number": {"R1"}}); err != nil {
		t.Fatal(err)
	}

	if checkout.Redirect.URL != "https://panel.aqayepardakht.ir/startpay/sandbox/T1" {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	for i := range 2 {
		if pin := server.Request(i).JSON(t)["pin"]; pin != "sandbox" {
			t.Errorf("pin of request %d = %v, want sandbox", i, pin)
		}
	}
}

var tx = gopay.Transaction{Gateway: aqayepardakht.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, aqayepardakht.Config{})
	server.JSON(verifyURL, http.StatusOK, `{"status":"success","code":"1"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"tracking_number": {"R1"}, "transid": {"T1"}})
	if err != nil {
		t.Fatal(err)
	}

	if want := (gopay.Transaction{Gateway: aqayepardakht.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500), ReferenceID: "R1"}); receipt.Transaction != want {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"pin": "P1", "amount": float64(1500), "transid": "T1"}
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
		{"not paid", url.Values{"transid": {"T1"}}, "", gopay.ErrNotPaid},
		{"another payment", url.Values{"tracking_number": {"R1"}, "transid": {"T2"}}, "", gopay.ErrMismatch},
		{"another amount", url.Values{"tracking_number": {"R1"}}, `{"status":"error","code":"-10"}`, gopay.ErrMismatch},
		{"verified before", url.Values{"tracking_number": {"R1"}}, `{"status":"error","code":"2"}`, gopay.ErrAlreadyVerified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, aqayepardakht.Config{})
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			receipt, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, aqayepardakht.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if (receipt != nil) != (tt.want == gopay.ErrAlreadyVerified) {
				t.Errorf("receipt = %+v", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(aqayepardakht.Gateway).Name(); got != aqayepardakht.Name {
		t.Errorf("Name() = %q, want %q", got, aqayepardakht.Name)
	}
}

var _ gopay.Gateway = (*aqayepardakht.Gateway)(nil)
