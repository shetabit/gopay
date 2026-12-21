package vandar_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/vandar"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	sendURL   = "POST ipg.vandar.io/api/v3/send"
	verifyURL = "POST ipg.vandar.io/api/v3/verify"
)

func newGateway(t *testing.T) (*vandar.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := vandar.New(vandar.Config{APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := vandar.New(vandar.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(sendURL, http.StatusOK, `{"status":1,"token":"T1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42",
		Payer: gopay.Payer{Mobile: "09121234567", NationalCode: "0012345678", Cards: []string{"6037991234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: vandar.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://ipg.vandar.io/v3/T1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantBody := map[string]any{
		"api_key": "K1", "amount": float64(15000), "callback_url": "https://shop.test/back",
		"description": "payment using vandar", "mobile_number": "09121234567", "national_code": "0012345678",
		"valid_card_number": "6037991234567890", "factorNumber": "42",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(sendURL, http.StatusUnprocessableEntity, `{"status":0,"errors":["amount is too low","api key is wrong"]}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1)})

	if e := gatewaytest.Error(t, err, vandar.Name, gopay.OpPurchase); e.Message != "amount is too low, api key is wrong" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: vandar.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"status":1,"amount":"15000.00","realAmount":14500,"wage":"500",
		"transId":159178352177,"cardNumber":"603799******7890","message":"ok"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"token": {"T1"}, "payment_status": {"OK"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "159178352177" || receipt.Card != "603799******7890" || receipt.Details["wage"] != "500" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"api_key": "K1", "token": "T1"}) {
		t.Errorf("request = %v", body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name    string
		params  url.Values
		body    string
		want    error
		message string
	}{
		{"failed", url.Values{"payment_status": {"FAILED"}}, "", gopay.ErrNotPaid, "پرداخت با شکست مواجه شد."},
		{"another token", url.Values{"token": {"T2"}}, "", gopay.ErrMismatch, ""},
		{"error", nil, `{"status":0,"error":"token is not valid"}`, nil, "token is not valid"},
		{"errors", nil, `{"status":0,"errors":["token is not valid"]}`, nil, "token is not valid"},
		{"nothing", nil, `{"status":0}`, nil, "خطای ناشناخته ای رخ داده است."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			e := gatewaytest.Error(t, err, vandar.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) || tt.message != "" && e.Message != tt.message {
				t.Errorf("error = %#v, want %v with the message %q", e, tt.want, tt.message)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(vandar.Gateway).Name(); got != vandar.Name {
		t.Errorf("Name() = %q, want %q", got, vandar.Name)
	}
}

var _ gopay.Gateway = (*vandar.Gateway)(nil)
