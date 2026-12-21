package payfa_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/payfa"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func newGateway(t *testing.T) (*payfa.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := payfa.New(payfa.Config{APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheAPIKey(t *testing.T) {
	if _, err := payfa.New(payfa.Config{}); err == nil {
		t.Error("New without an api key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST payment.payfa.com/v2/api/Transaction/Request", http.StatusOK, `{"paymentId":"P1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42",
		Payer: gopay.Payer{Mobile: "09121234567", Cards: []string{"6037991234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: payfa.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://payment.payfa.ir/v2/api/Transaction/Pay/P1" {
		t.Errorf("checkout = %+v", checkout)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"amount": float64(15000), "callbackUrl": "https://shop.test/back", "mobileNumber": "09121234567",
		"invoiceId": "42", "cardNumber": "6037991234567890",
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("X-API-Key") != "K1" {
		t.Errorf("request = %v with the key %q\nwant %v", body, request.Header.Get("X-API-Key"), wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST payment.payfa.com/v2/api/Transaction/Request", http.StatusUnauthorized, `{"title":"the api key is not valid","status":401}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, payfa.Name, gopay.OpPurchase); e.Message != "the api key is not valid" || e.Code != "401" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: payfa.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST payment.payfa.com/v2/api/Transaction/Verify/P1", http.StatusOK, `{"transactionId":"R1","cardNumber":"603799******7890"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"paymentId": {"P1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Details["cardNumber"] != "603799******7890" {
		t.Errorf("receipt = %+v", receipt)
	}
	if got := server.Request(0).Header.Get("X-API-Key"); got != "K1" {
		t.Errorf("api key = %q", got)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST payment.payfa.com/v2/api/Transaction/Verify/P1", http.StatusBadRequest, `{"message":"the payment was not completed"}`)

	_, err := g.Verify(context.Background(), tx, nil)
	if e := gatewaytest.Error(t, err, payfa.Name, gopay.OpVerify); e.Message != "the payment was not completed" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Verify(context.Background(), tx, url.Values{"paymentId": {"P2"}}); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another payment: error %v, want ErrMismatch", err)
	}
}

func TestName(t *testing.T) {
	if got := new(payfa.Gateway).Name(); got != payfa.Name {
		t.Errorf("Name() = %q, want %q", got, payfa.Name)
	}
}

var _ gopay.Gateway = (*payfa.Gateway)(nil)
