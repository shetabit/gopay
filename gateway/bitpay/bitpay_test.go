package bitpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/bitpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	sendURL   = "POST bitpay.ir/payment/gateway-send"
	resultURL = "POST bitpay.ir/payment/gateway-result-second"
)

func newGateway(t *testing.T) (*bitpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := bitpay.New(bitpay.Config{APIToken: "A1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheToken(t *testing.T) {
	if _, err := bitpay.New(bitpay.Config{}); err == nil {
		t.Error("New without a token: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Text(sendURL, http.StatusOK, "text/html", "123456")

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Rials(10000), OrderID: "42", Description: "a book", Payer: gopay.Payer{Name: "Ali", Email: "ali@example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: bitpay.Name, ID: "123456", OrderID: "42", Amount: gopay.Rials(10000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://bitpay.ir/payment/gateway-123456-get" {
		t.Errorf("redirect = %+v", r)
	}
	wantForm := url.Values{"api": {"A1"}, "amount": {"10000"}, "redirect": {"https://shop.test/back"}, "factorId": {"42"},
		"name": {"Ali"}, "email": {"ali@example.test"}, "description": {"a book"}}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("request = %v, want %v", form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, code := range map[string]string{"-2": "-2", "<html>bad gateway</html>": ""} {
		g, server := newGateway(t)
		server.Text(sendURL, http.StatusOK, "text/html", answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000)})

		if e := gatewaytest.Error(t, err, bitpay.Name, gopay.OpPurchase); e.Code != code {
			t.Errorf("%s: error = %#v, want the code %q", answer, e, code)
		}
	}
}

var (
	tx       = gopay.Transaction{Gateway: bitpay.Name, ID: "123456", OrderID: "42", Amount: gopay.Rials(10000)}
	callback = url.Values{"trans_id": {"transaction-1"}, "id_get": {"123456"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(resultURL, http.StatusOK, `{"status":1,"amount":10000,"cardNum":"6037****1234","factorId":"42"}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "transaction-1" || receipt.Card != "6037****1234" || receipt.Details["factorId"] != "42" {
		t.Errorf("receipt = %+v", receipt)
	}
	want := url.Values{"api": {"A1"}, "id_get": {"123456"}, "trans_id": {"transaction-1"}, "json": {"1"}}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, want) {
		t.Errorf("verification = %v, want %v", form, want)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
		code   string
	}{
		"of another":                         {params: url.Values{"trans_id": {"transaction-1"}, "id_get": {"654321"}}, want: gopay.ErrMismatch},
		"without its id":                     {params: url.Values{"id_get": {"123456"}}, want: gopay.ErrMissingData},
		"not paid":                           {answer: `{"status":-4}`, want: gopay.ErrNotPaid, code: "-4"},
		"verified before":                    {answer: `{"status":11,"amount":10000,"cardNum":"6037****1234","factorId":"42"}`, want: gopay.ErrAlreadyVerified, code: "11"},
		"verified before without its amount": {answer: `{"status":11}`, want: gopay.ErrAlreadyVerified, code: "11"},
		"without its amount":                 {answer: `{"status":1,"factorId":"42"}`, want: gopay.ErrMismatch},
		"of another amount":                  {answer: `{"status":1,"amount":5000,"factorId":"42"}`, want: gopay.ErrMismatch},
		"of another order":                   {answer: `{"status":1,"amount":10000,"factorId":"43"}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(resultURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, bitpay.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "transaction-1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(bitpay.Gateway).Name(); got != bitpay.Name {
		t.Errorf("Name() = %q, want %q", got, bitpay.Name)
	}
}

var _ gopay.Gateway = (*bitpay.Gateway)(nil)
