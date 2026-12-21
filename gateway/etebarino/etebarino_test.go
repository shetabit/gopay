package etebarino_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/etebarino"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST api.etebarino.com/public/merchant/request-payment"
	verifyURL  = "POST api.etebarino.com/public/merchant/verify-payment"
)

func newGateway(t *testing.T) (*etebarino.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := etebarino.New(etebarino.Config{
		MerchantID: "M1", TerminalID: "terminal-1", Username: "the-user", Password: "the-password",
		CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := etebarino.New(etebarino.Config{MerchantID: "M1", TerminalID: "terminal-1"}); err == nil {
		t.Error("New without a username and a password: no error")
	}
}

var items = etebarino.Items{
	{ProductGroup: 1000, Amount: gopay.Tomans(1000), Description: "a book"},
	{ProductGroup: 2000, Amount: gopay.Tomans(500), Description: "a pen"},
}

func TestPurchase(t *testing.T) {
	for name, answer := range map[string]string{"text": "T1", "json": `{"token":"T1"}`} {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			server.Text(requestURL, http.StatusOK, "text/plain", answer)

			checkout, err := g.Purchase(context.Background(), gopay.Invoice{
				Amount: gopay.Tomans(1500), OrderID: "order-1", Options: []gopay.Option{items},
			})
			if err != nil {
				t.Fatal(err)
			}

			want := gopay.Transaction{Gateway: etebarino.Name, ID: "T1", OrderID: "order-1", Amount: gopay.Tomans(1500)}
			if checkout.Transaction != want {
				t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
			}
			wantRedirect := gopay.Redirect{
				Method: http.MethodGet, URL: "https://panel.etebarino.com/gateway/public/ipg", Fields: map[string]string{"token": "T1"},
			}
			if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
				t.Errorf("redirect = %+v", checkout.Redirect)
			}
			wantBody := map[string]any{
				"terminalCode": "terminal-1", "terminalUser": "the-user", "merchantCode": "M1", "terminalPass": "the-password",
				"merchantRefCode": float64(533768010000024), "description": "payment using etebarino",
				"returnUrl": "https://shop.test/back",
				"paymentItems": []any{
					map[string]any{"productGroup": float64(1000), "amount": float64(10000), "description": "a book"},
					map[string]any{"productGroup": float64(2000), "amount": float64(5000), "description": "a pen"},
				},
			}
			if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
				t.Errorf("request = %v\nwant %v", body, wantBody)
			}
		})
	}
}

func TestPurchaseNeedsItemsOfTheAmount(t *testing.T) {
	g, _ := newGateway(t)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("purchase without items: error %v, want ErrMissingData", err)
	}
	_, err = g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(2000), Options: []gopay.Option{items}})
	if !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("purchase of items of another amount: error %v, want ErrInvalidAmount", err)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(requestURL, http.StatusBadRequest, "text/plain", "the merchant is not valid")

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), Options: []gopay.Option{items}})

	if e := gatewaytest.Error(t, err, etebarino.Name, gopay.OpPurchase); e.Message != "the merchant is not valid" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: etebarino.Name, ID: "T1", OrderID: "order-1", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"status":"OK"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"referenceCode": {"R1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Transaction.ID != "T1" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{
		"terminalCode": "terminal-1", "terminalUser": "the-user", "merchantCode": "M1", "terminalPass": "the-password",
		"merchantRefCode": float64(533768010000024), "referenceCode": "R1",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(verifyURL, http.StatusBadRequest, "text/plain", "the reference code is not valid")

	_, err := g.Verify(context.Background(), tx, url.Values{"referenceCode": {"R1"}})
	if e := gatewaytest.Error(t, err, etebarino.Name, gopay.OpVerify); e.Message != "the reference code is not valid" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Verify(context.Background(), tx, nil); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("verify without a reference code: error %v, want ErrMissingData", err)
	}
}

func TestName(t *testing.T) {
	if got := new(etebarino.Gateway).Name(); got != etebarino.Name {
		t.Errorf("Name() = %q, want %q", got, etebarino.Name)
	}
}

var _ gopay.Gateway = (*etebarino.Gateway)(nil)
