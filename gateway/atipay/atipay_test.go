package atipay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/atipay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL  = "POST mipg.atipay.net/v1/get-token"
	verifyURL = "POST mipg.atipay.net/v1/verify-payment"
)

func newGateway(t *testing.T) (*atipay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := atipay.New(atipay.Config{APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheKey(t *testing.T) {
	if _, err := atipay.New(atipay.Config{}); err == nil {
		t.Error("New without a key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"status":1,"token":"token-1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Rials(10000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: atipay.Name, ID: "token-1", OrderID: "42", Amount: gopay.Rials(10000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://mipg.atipay.net/v1/redirect-to-gateway", Fields: map[string]string{"token": "token-1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	wantBody := map[string]any{"apiKey": "K1", "redirectUrl": "https://shop.test/back", "invoiceNumber": "42",
		"amount": float64(10000), "cellNumber": "09121234567"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string]string{
		`{"status":2,"errorDescription":"the key is wrong"}`: "the key is wrong",
		`{"faMessage":"کلید نامعتبر است"}`:                   "کلید نامعتبر است",
		`{"status":1}`: "the answer of the gateway has no token",
	} {
		g, server := newGateway(t)
		server.JSON(tokenURL, http.StatusOK, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000)})

		if e := gatewaytest.Error(t, err, atipay.Name, gopay.OpPurchase); !strings.Contains(e.Error(), want) {
			t.Errorf("%s: error = %#v, want the message %s", answer, e, want)
		}
	}
}

var (
	tx       = gopay.Transaction{Gateway: atipay.Name, ID: "token-1", OrderID: "42", Amount: gopay.Rials(10000)}
	callback = url.Values{"state": {"OK"}, "status": {"2"}, "reservationNumber": {"42"}, "referenceNumber": {"reference-1"},
		"terminalId": {"T1"}, "traceNumber": {"trace-1"}, "maskedPan": {"6037****1234"}, "rrn": {"rrn-1"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"amount":10000}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "reference-1" || receipt.Card != "6037****1234" || receipt.Details["rrn"] != "rrn-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"apiKey": "K1", "referenceNumber": "reference-1"}) {
		t.Errorf("verification = %v", body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		answer  string
		want    error
		code    string
		message string
	}{
		"canceled":           {params: url.Values{"state": {"CanceledByUser"}}, want: gopay.ErrNotPaid, code: "CanceledByUser", message: "پرداخت توسط شما لغو شده است."},
		"failed":             {params: url.Values{"state": {"Unheard"}}, want: gopay.ErrNotPaid, code: "Unheard", message: "خطای نامشخص در عملیات پرداخت"},
		"of another order":   {params: url.Values{"state": {"OK"}, "reservationNumber": {"43"}, "referenceNumber": {"reference-1"}}, want: gopay.ErrMismatch},
		"without reference":  {params: url.Values{"state": {"OK"}}, want: gopay.ErrMissingData},
		"of another amount":  {answer: `{"amount":5000}`, want: gopay.ErrMismatch},
		"without its amount": {answer: `{"status":0}`},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, atipay.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code || test.message != "" && e.Message != test.message {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(atipay.Gateway).Name(); got != atipay.Name {
		t.Errorf("Name() = %q, want %q", got, atipay.Name)
	}
}

var _ gopay.Gateway = (*atipay.Gateway)(nil)
