package novinopay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/novinopay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST api.novinopay.com/payment/ipg/v2/request"
	verifyURL  = "POST api.novinopay.com/payment/ipg/v2/verification"
)

func newGateway(t *testing.T) (*novinopay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := novinopay.New(novinopay.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNew(t *testing.T) {
	if _, err := novinopay.New(novinopay.Config{}); err == nil {
		t.Error("New without a merchant: no error")
	}
	server := gatewaytest.NewServer(t)
	server.JSON(requestURL, http.StatusOK, `{"status":"100","data":{"authority":"A1","payment_url":"https://pay.novinopay.com/A1"}}`)
	g, err := novinopay.New(novinopay.Config{Sandbox: true, CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)}); err != nil {
		t.Fatal(err)
	}
	if got := server.Request(0).JSON(t)["merchant_id"]; got != "test" {
		t.Errorf("the merchant of the sandbox = %v", got)
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"status":"100","message":"done","data":{"authority":"A1","payment_url":"https://pay.novinopay.com/A1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42", Description: "a book",
		Payer: gopay.Payer{Name: "Ali", Mobile: "9121234567", Email: "ali@example.test", Cards: []string{"6037991234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: novinopay.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://pay.novinopay.com/A1" {
		t.Errorf("redirect = %+v", r)
	}
	wantBody := map[string]any{"merchant_id": "M1", "amount": float64(10000), "callback_url": "https://shop.test/back", "invoice_id": "42",
		"description": "a book", "mobile": "09121234567", "email": "ali@example.test", "name": "Ali", "card_pan": "6037991234567890"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string][2]string{
		`{"status":"-101","message":"error","data":null}`:       {"-101", "کد پذیرنده وارد شده نامعتبر یا غیرفعال است."},
		`{"status":"-999","message":"پیغام درگاه","data":null}`: {"-999", "پیغام درگاه"},
	} {
		g, server := newGateway(t)
		server.JSON(requestURL, http.StatusOK, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

		if e := gatewaytest.Error(t, err, novinopay.Name, gopay.OpPurchase); e.Code != want[0] || e.Message != want[1] {
			t.Errorf("error = %#v, want %v", e, want)
		}
	}
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"status":"100","message":"done","data":null}`)
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)}); err == nil {
		t.Error("purchase without an authority: no error")
	}
}

var (
	tx       = gopay.Transaction{Gateway: novinopay.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"PaymentStatus": {"OK"}, "Authority": {"A1"}}
)

const verified = `{"status":"100","message":"done","data":{"ref_id":"R1","card_pan":"603799******7890","amount":10000}}`

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, verified)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Card != "603799******7890" {
		t.Errorf("receipt = %+v", receipt)
	}
	want := map[string]any{"merchant_id": "M1", "amount": float64(10000), "authority": "A1"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, want) {
		t.Errorf("verification = %v, want %v", body, want)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
		code   string
	}{
		"canceled":        {params: url.Values{"PaymentStatus": {"NOK"}, "Authority": {"A1"}}, want: gopay.ErrNotPaid},
		"of another":      {params: url.Values{"PaymentStatus": {"OK"}, "Authority": {"A2"}}, want: gopay.ErrMismatch},
		"verified before": {answer: `{"status":"101","message":"verified before","data":{"ref_id":"R1"}}`, want: gopay.ErrAlreadyVerified, code: "101"},
		"of another sum":  {answer: `{"status":"-110","message":"error","data":null}`, want: gopay.ErrMismatch, code: "-110"},
		"waiting":         {answer: `{"status":"-111","data":null}`, want: gopay.ErrPending, code: "-111"},
		"failed":          {answer: `{"status":"-112","data":null}`, want: gopay.ErrNotPaid, code: "-112"},
		"without its ref": {answer: `{"status":"100","message":"done","data":null}`},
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

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, novinopay.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "R1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(novinopay.Gateway).Name(); got != novinopay.Name {
		t.Errorf("Name() = %q, want %q", got, novinopay.Name)
	}
}

var _ gopay.Gateway = (*novinopay.Gateway)(nil)
