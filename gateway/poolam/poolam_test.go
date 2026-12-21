package poolam_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/poolam"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func newGateway(t *testing.T) (*poolam.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := poolam.New(poolam.Config{APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := poolam.New(poolam.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST poolam.ir/invoice/request/", http.StatusOK, `{"status":1,"invoice_key":"I1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: poolam.Name, ID: "I1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://poolam.ir/invoice/pay/I1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantForm := url.Values{"api_key": {"K1"}, "amount": {"15000"}, "return_url": {"https://shop.test/back"}}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("form = %v, want %v", form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	for body, want := range map[string]string{
		`{"status":0,"errorCode":2,"errorDescription":"the api key is not valid"}`: "the api key is not valid",
		`{"status":0}`: "خطای ناشناخته ای رخ داده است.",
	} {
		g, server := newGateway(t)
		server.JSON("POST poolam.ir/invoice/request/", http.StatusOK, body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

		if e := gatewaytest.Error(t, err, poolam.Name, gopay.OpPurchase); e.Message != want {
			t.Errorf("error = %#v, want the message %q", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: poolam.Name, ID: "I1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST poolam.ir/invoice/check/I1", http.StatusOK, `{"status":1,"bank_code":"B1","amount":15000}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"invoice_key": {"I1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "B1" || receipt.Details["amount"] != "15000" {
		t.Errorf("receipt = %+v", receipt)
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, url.Values{"api_key": {"K1"}}) {
		t.Errorf("form = %v", form)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST poolam.ir/invoice/check/I1", http.StatusOK, `{"status":0,"errorDescription":"transaction was not paid"}`)

	_, err := g.Verify(context.Background(), tx, nil)
	if e := gatewaytest.Error(t, err, poolam.Name, gopay.OpVerify); e.Message != "transaction was not paid" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Verify(context.Background(), tx, url.Values{"invoice_key": {"I2"}}); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another invoice: error %v, want ErrMismatch", err)
	}
}

func TestName(t *testing.T) {
	if got := new(poolam.Gateway).Name(); got != poolam.Name {
		t.Errorf("Name() = %q, want %q", got, poolam.Name)
	}
}

var _ gopay.Gateway = (*poolam.Gateway)(nil)
