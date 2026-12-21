package nextpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/nextpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL  = "POST nextpay.org/nx/gateway/token"
	verifyURL = "POST nextpay.org/nx/gateway/verify"
)

func newGateway(t *testing.T) (*nextpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := nextpay.New(nextpay.Config{APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := nextpay.New(nextpay.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"code":-1,"trans_id":"T1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "a book",
		Payer:   gopay.Payer{Name: "Ali", Mobile: "09121234567", Cards: []string{"6037991234567890"}},
		Options: []gopay.Option{nextpay.CustomFields{"cart": "7"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: nextpay.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://nextpay.org/nx/gateway/payment/T1" {
		t.Errorf("redirect = %+v", r)
	}
	wantForm := url.Values{
		"api_key": {"K1"}, "order_id": {"42"}, "amount": {"1500"}, "callback_uri": {"https://shop.test/back"},
		"customer_phone": {"09121234567"}, "payer_name": {"Ali"}, "payer_desc": {"a book"},
		"allowed_card": {"6037991234567890"}, "custom_json_fields": {`{"cart":"7"}`},
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("request = %v\nwant %v", form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"code":-33}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, nextpay.Name, gopay.OpPurchase); e.Code != "-33" || e.Message != "کلید مجوز دهی صحیح نیست" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: nextpay.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"code":0,"amount":1500,"order_id":"42","card_holder":"603799******7890",
		"Shaparak_Ref_Id":"S1","custom":{}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"trans_id": {"T1"}, "order_id": {"42"}, "amount": {"1500"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "S1" || receipt.Card != "603799******7890" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantForm := url.Values{"api_key": {"K1"}, "order_id": {"42"}, "amount": {"1500"}, "trans_id": {"T1"}}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("request = %v", form)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
	}{
		"of another":   {params: url.Values{"trans_id": {"T9"}}, want: gopay.ErrMismatch},
		"rejected":     {answer: `{"code":-2}`, want: gopay.ErrNotPaid},
		"canceled":     {answer: `{"code":-4}`, want: gopay.ErrNotPaid},
		"in the bank":  {answer: `{"code":-3}`, want: gopay.ErrPending},
		"other amount": {answer: `{"code":0,"amount":900,"Shaparak_Ref_Id":"S1"}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}

			_, err := g.Verify(context.Background(), tx, test.params)

			gatewaytest.Error(t, err, nextpay.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(nextpay.Gateway).Name(); got != nextpay.Name {
		t.Errorf("Name() = %q, want %q", got, nextpay.Name)
	}
}

var _ gopay.Gateway = (*nextpay.Gateway)(nil)
