package refah_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/refah"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	purchaseURL = "POST pna.shaparak.ir/refipg/api/purchase"
	confirmURL  = "POST pna.shaparak.ir/refipg/api/confirm-transaction"
)

func newGateway(t *testing.T) (*refah.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := refah.New(refah.Config{
		Username: "U1", Password: "P1", TerminalNumber: "T1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := refah.New(refah.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a terminal number: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchaseURL, http.StatusOK, `{"success":true,"data":{"token":12345}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: refah.Name, ID: "12345", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://pna.shaparak.ir/refui", Fields: map[string]string{"token": "12345"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	wantBody := map[string]any{
		"userName": "U1", "password": "P1", "amount": float64(15000), "callBack": "https://shop.test/back",
		"celNo": "09121234567", "additionalData": "payment using refah", "terminalNumber": "T1", "orderId": "42",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	for body, want := range map[string]string{
		`{"success":false,"errors":[{"message":"the terminal is not valid"}]}`: "the terminal is not valid",
		`{"success":true,"data":{"token":0}}`:                                  "",
	} {
		g, server := newGateway(t)
		server.JSON(purchaseURL, http.StatusOK, body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

		if e := gatewaytest.Error(t, err, refah.Name, gopay.OpPurchase); want != "" && e.Message != want {
			t.Errorf("error = %#v, want the message %q", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: refah.Name, ID: "12345", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(confirmURL, http.StatusOK, `{"success":true,"data":{"rrn":"R1"}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"RRN": {"100"}, "status": {"0"}, "Token": {"12345"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"userName": "U1", "password": "P1", "amount": float64(15000), "token": "12345"}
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
		{"not paid", url.Values{"RRN": {"0"}, "status": {"1"}}, "", gopay.ErrNotPaid},
		{"another token", url.Values{"RRN": {"100"}, "status": {"0"}, "Token": {"9"}}, "", gopay.ErrMismatch},
		{"refused", url.Values{"RRN": {"100"}, "status": {"0"}}, `{"success":false,"errors":[{"message":"the token is not valid"}]}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(confirmURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, refah.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(refah.Gateway).Name(); got != refah.Name {
		t.Errorf("Name() = %q, want %q", got, refah.Name)
	}
}

var _ gopay.Gateway = (*refah.Gateway)(nil)
