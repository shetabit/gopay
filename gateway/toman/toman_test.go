package toman_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/toman"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	dealsURL  = "POST escrow-api.toman.ir/api/v1/users/me/shops/my-shop/deals"
	verifyURL = "PATCH escrow-api.toman.ir/api/v1/users/me/shops/my-shop/deals/trace-1/verify"
)

func newGateway(t *testing.T) (*toman.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := toman.New(toman.Config{ShopSlug: "my-shop", AuthCode: "A1", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheShop(t *testing.T) {
	if _, err := toman.New(toman.Config{ShopSlug: "my-shop"}); err == nil {
		t.Error("New without an auth code: no error")
	}
}

var (
	auth    = "Basic " + base64.StdEncoding.EncodeToString([]byte("my-shop:A1"))
	deal    = toman.Deal(`{"price":10000,"items":[{"name":"a book"}]}`)
	invoice = gopay.Invoice{Amount: gopay.Rials(10000), OrderID: "42", Options: []gopay.Option{deal}}
)

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(dealsURL, http.StatusCreated, `{"trace_number":"trace-1"}`)

	checkout, err := g.Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: toman.Name, ID: "trace-1", OrderID: "42", Amount: invoice.Amount}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://escrow-api.toman.ir/api/v1/deals/trace-1/redirect" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	wantBody := map[string]any{"price": float64(10000), "items": []any{map[string]any{"name": "a book"}}}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != auth {
		t.Errorf("request = %v with %q", body, request.Header.Get("Authorization"))
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(dealsURL, http.StatusBadRequest, `{"errors":["the shop is unknown","the price is missing"]}`)

	_, err := g.Purchase(context.Background(), invoice)

	if e := gatewaytest.Error(t, err, toman.Name, gopay.OpPurchase); e.Code != "400" || e.Message != "the shop is unknown | the price is missing" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000)}); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("purchase without a deal: error %v, want ErrMissingData", err)
	}
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000), Options: []gopay.Option{toman.Deal(`[1]`)}}); err == nil {
		t.Error("purchase with a deal that is not an object: no error")
	}
}

var tx = gopay.Transaction{Gateway: toman.Name, ID: "trace-1", OrderID: "42", Amount: gopay.Rials(10000)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"state": {"funded"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "trace-1" || server.Request(0).Header.Get("Authorization") != auth {
		t.Errorf("receipt = %+v", receipt)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)

	_, err := g.Verify(context.Background(), tx, url.Values{"state": {"canceled"}})

	if e := gatewaytest.Error(t, err, toman.Name, gopay.OpVerify); !errors.Is(err, gopay.ErrNotPaid) || e.Code != "canceled" {
		t.Errorf("error = %#v", e)
	}
	server.JSON(verifyURL, http.StatusNotFound, `{"errors":["the deal was not found"]}`)
	if _, err := g.Verify(context.Background(), tx, url.Values{"state": {"funded"}}); err == nil {
		t.Error("verify of an unknown deal: no error")
	}
}

func TestName(t *testing.T) {
	if got := new(toman.Gateway).Name(); got != toman.Name {
		t.Errorf("Name() = %q, want %q", got, toman.Name)
	}
}

var _ gopay.Gateway = (*toman.Gateway)(nil)
