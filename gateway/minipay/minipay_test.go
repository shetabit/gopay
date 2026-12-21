package minipay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/minipay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST v1.minipay.me/api/pg/request/"
	verifyURL  = "POST v1.minipay.me/api/pg/verify/"
)

func newGateway(t *testing.T) (*minipay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := minipay.New(minipay.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := minipay.New(minipay.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"data":{"authority":"A 1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: minipay.Name, ID: "A 1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://ipg.minipay.me/?authority=A+1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantBody := map[string]any{
		"merchant_id": "M1", "amount": float64(15000), "callback_url": "https://shop.test/back",
		"description": "payment using minipay", "metadata": map[string]any{"mobile": "09121234567", "order_id": "42"},
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	for _, tt := range []struct {
		status  int
		body    string
		message string
	}{
		{http.StatusUnprocessableEntity, `{"messages":[{"text":"the merchant is not valid"}]}`, "the merchant is not valid"},
		{http.StatusInternalServerError, `{}`, "خطا در هنگام درخواست برای پرداخت رخ داده است."},
	} {
		g, server := newGateway(t)
		server.JSON(requestURL, tt.status, tt.body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

		if e := gatewaytest.Error(t, err, minipay.Name, gopay.OpPurchase); e.Message != tt.message {
			t.Errorf("error = %#v, want the message %q", e, tt.message)
		}
	}
}

var tx = gopay.Transaction{Gateway: minipay.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"data":{"id":"R1","installments_count":4,"price":15000,"credit_price":16000}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"Authority": {"A1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Details["installments_count"] != "4" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"merchant_id": "M1", "authority": "A1", "amount": float64(15000)}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusBadRequest, `{"messages":[{"text":"the payment was not completed"}]}`)

	_, err := g.Verify(context.Background(), tx, nil)
	if e := gatewaytest.Error(t, err, minipay.Name, gopay.OpVerify); e.Message != "the payment was not completed" || e.Code != "400" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Verify(context.Background(), tx, url.Values{"Authority": {"A2"}}); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another authority: error %v, want ErrMismatch", err)
	}
}

func TestName(t *testing.T) {
	if got := new(minipay.Gateway).Name(); got != minipay.Name {
		t.Errorf("Name() = %q, want %q", got, minipay.Name)
	}
}

var _ gopay.Gateway = (*minipay.Gateway)(nil)
