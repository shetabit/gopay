package irandargah_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/irandargah"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func newGateway(t *testing.T, cfg irandargah.Config) (*irandargah.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	if cfg.MerchantID == "" && !cfg.Sandbox {
		cfg.MerchantID = "M1"
	}
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	g, err := irandargah.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := irandargah.New(irandargah.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
	if _, err := irandargah.New(irandargah.Config{Sandbox: true}); err != nil {
		t.Errorf("New of the sandbox without a merchant id: %v", err)
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, irandargah.Config{})
	server.JSON("POST dargaah.com/payment", http.StatusOK, `{"status":200,"authority":"A1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "order 42",
		Payer: gopay.Payer{Mobile: "09121234567", Cards: []string{"6037991234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: irandargah.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://dargaah.com/ird/startpay/A1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantForm := url.Values{
		"merchantID": {"M1"}, "amount": {"15000"}, "callbackURL": {"https://shop.test/back"}, "orderId": {"42"},
		"cardNumber": {"6037991234567890"}, "mobile": {"09121234567"}, "description": {"order 42"},
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("form = %v\nwant %v", form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, irandargah.Config{})
	server.JSON("POST dargaah.com/payment", http.StatusOK, `{"status":-10}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(5000)})

	if e := gatewaytest.Error(t, err, irandargah.Name, gopay.OpPurchase); e.Code != "-10" || e.Message != "مبلغ تراکنش کمتر از ۱۰،۰۰۰ ریال است" {
		t.Errorf("error = %#v", e)
	}
}

func TestSandbox(t *testing.T) {
	g, server := newGateway(t, irandargah.Config{Sandbox: true})
	server.JSON("POST dargaah.com/sandbox/payment", http.StatusOK, `{"status":200,"authority":"A1"}`)
	server.JSON("POST dargaah.com/sandbox/verification", http.StatusOK, `{"status":100,"refId":"R1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(15000)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Verify(context.Background(), checkout.Transaction, url.Values{"code": {"100"}}); err != nil {
		t.Fatal(err)
	}

	if checkout.Redirect.URL != "https://dargaah.com/sandbox/ird/startpay/A1" || server.Request(0).Form(t).Get("merchantID") != "TEST" {
		t.Errorf("checkout = %+v, form = %v", checkout, server.Request(0).Form(t))
	}
}

var tx = gopay.Transaction{Gateway: irandargah.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, irandargah.Config{})
	server.JSON("POST dargaah.com/verification", http.StatusOK,
		`{"status":100,"message":"ok","refId":"R1","orderId":"42","cardNumber":"603799******7890"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"code": {"100"}, "authority": {"A1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Card != "603799******7890" || receipt.Details["message"] != "ok" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"merchantID": "M1", "authority": "A1", "amount": float64(15000), "orderId": "42"}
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
		{"canceled", url.Values{"code": {"-1"}}, "", gopay.ErrNotPaid},
		{"another authority", url.Values{"code": {"100"}, "authority": {"A2"}}, "", gopay.ErrMismatch},
		{"another amount", url.Values{"code": {"100"}}, `{"status":-11}`, gopay.ErrMismatch},
		{"verified before", url.Values{"code": {"100"}}, `{"status":101,"refId":"R1"}`, gopay.ErrAlreadyVerified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, irandargah.Config{})
			if tt.body != "" {
				server.JSON("POST dargaah.com/verification", http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, irandargah.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(irandargah.Gateway).Name(); got != irandargah.Name {
		t.Errorf("Name() = %q, want %q", got, irandargah.Name)
	}
}

var _ gopay.Gateway = (*irandargah.Gateway)(nil)
