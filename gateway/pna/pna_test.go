package pna_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/pna"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	saleURL    = "POST pna.shaparak.ir/mhipg/api/Payment/NormalSale"
	confirmURL = "POST pna.shaparak.ir/mhipg/api/Payment/confirm"
)

func newGateway(t *testing.T) (*pna.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := pna.New(pna.Config{CorporationPin: "C1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCorporationPin(t *testing.T) {
	if _, err := pna.New(pna.Config{}); err == nil {
		t.Error("New without a corporation pin: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(saleURL, http.StatusOK, `{"status":0,"token":"T1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "order-1", Payer: gopay.Payer{Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: pna.Name, ID: "T1", OrderID: "order-1", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want || checkout.Redirect.URL != "https://pna.shaparak.ir/mhui/home/index/T1" {
		t.Errorf("checkout = %+v", checkout)
	}
	wantBody := map[string]any{
		"CorporationPin": "C1", "Amount": float64(15000), "OrderId": "533768010000024",
		"CallBackUrl": "https://shop.test/back", "AdditionalData": "payment using pna", "Originator": "09121234567",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	for _, tt := range []struct{ body, code, message string }{
		{`{"status":-1,"message":"the pin is not valid"}`, "-1", "the pin is not valid"},
		{`{"title":"One or more validation errors occurred.","status":400,"errors":{"Amount":["is low"]}}`, "400", "One or more validation errors occurred."},
	} {
		g, server := newGateway(t)
		server.JSON(saleURL, http.StatusOK, tt.body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

		if e := gatewaytest.Error(t, err, pna.Name, gopay.OpPurchase); e.Code != tt.code || e.Message != tt.message {
			t.Errorf("error = %#v, want %s %q", e, tt.code, tt.message)
		}
	}
}

var tx = gopay.Transaction{Gateway: pna.Name, ID: "T1", OrderID: "order-1", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	for _, status := range []string{"0", "2"} {
		g, server := newGateway(t)
		server.JSON(confirmURL, http.StatusOK, `{"status":`+status+`,"rrn":"R1","cardNumberMasked":"603799******7890","token":"T1"}`)

		receipt, err := g.Verify(context.Background(), tx, url.Values{"Token": {"T1"}})
		if err != nil {
			t.Fatal(err)
		}

		if receipt.ReferenceID != "R1" || receipt.Card != "603799******7890" {
			t.Errorf("receipt = %+v", receipt)
		}
		if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"CorporationPin": "C1", "Token": "T1"}) {
			t.Errorf("request = %v", body)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	for _, body := range []string{`{"status":-1}`, `{"status":0,"rrn":"0"}`, `{"status":0}`} {
		g, server := newGateway(t)
		server.JSON(confirmURL, http.StatusOK, body)

		_, err := g.Verify(context.Background(), tx, nil)

		gatewaytest.Error(t, err, pna.Name, gopay.OpVerify)
	}
	g, _ := newGateway(t)
	if _, err := g.Verify(context.Background(), tx, url.Values{"token": {"T2"}}); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another token: error %v, want ErrMismatch", err)
	}
}

func TestName(t *testing.T) {
	if got := new(pna.Gateway).Name(); got != pna.Name {
		t.Errorf("Name() = %q, want %q", got, pna.Name)
	}
}

var _ gopay.Gateway = (*pna.Gateway)(nil)
