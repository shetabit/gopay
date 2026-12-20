package panapal_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/panapal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := panapal.New(panapal.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPayment(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.JSON("POST paanapardakht.com/webservice/rest/PaymentRequest", http.StatusOK, `{"Status":100,"Authority":"A1"}`)
	server.JSON("POST paanapardakht.com/webservice/rest/PaymentVerification", http.StatusOK, `{"Status":100,"RefID":"R1"}`)
	g, err := panapal.New(panapal.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(2500)})
	if err != nil {
		t.Fatal(err)
	}
	if checkout.Transaction.Gateway != panapal.Name || checkout.Redirect.URL != "https://paanapardakht.com/startPay/A1" {
		t.Errorf("checkout = %+v", checkout)
	}
	receipt, err := g.Verify(context.Background(), checkout.Transaction,
		url.Values{"PaymentStatus": {"OK"}, "Authority": {"A1"}})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.ReferenceID != "R1" || receipt.Gateway != panapal.Name {
		t.Errorf("receipt = %+v", receipt)
	}
}

var _ gopay.Gateway = (*panapal.Gateway)(nil)
