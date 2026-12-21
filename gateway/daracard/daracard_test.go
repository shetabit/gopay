package daracard_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/daracard"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST ipg.daracard.co/api/v0/Request/PaymentRequest/"
	verifyURL  = "POST ipg.daracard.co/api/v0/Advice/Verify/"
)

var key = base64.StdEncoding.EncodeToString([]byte("123456789012345678901234"))

func newGateway(t *testing.T) (*daracard.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := daracard.New(daracard.Config{
		MerchantID: key, TerminalID: "terminal-1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	for _, cfg := range []daracard.Config{
		{TerminalID: "terminal-1"},
		{MerchantID: key},
		{MerchantID: "not a key", TerminalID: "terminal-1"},
		{MerchantID: base64.StdEncoding.EncodeToString([]byte("short")), TerminalID: "terminal-1"},
	} {
		if _, err := daracard.New(cfg); err == nil {
			t.Errorf("New(%+v): no error", cfg)
		}
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"ResultData":{"PurchaseToken":"T1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: daracard.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://ipg.daracard.co/#/purchase/", Fields: map[string]string{"token": "T1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	body := server.Request(0).JSON(t)
	if !regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d$`).MatchString(body["LocalDateTime"].(string)) {
		t.Errorf("LocalDateTime = %v", body["LocalDateTime"])
	}
	delete(body, "LocalDateTime")
	wantBody := map[string]any{
		"TerminalId": "terminal-1", "MerchantId": key, "description": "payment using daracard", "Amount": float64(15000),
		"OrderId": "42", "ReturnUrl": "https://shop.test/back",
		// the base64 of the signature in base64, as multipay signs
		"SignData": base64.StdEncoding.EncodeToString([]byte("8fAo+mG40x7YMLFLfcGotEuXvRcQEl/9")),
	}
	if !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseSignsAWholeBlockWithABlockOfPadding(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.JSON(requestURL, http.StatusOK, `{"ResultData":{"PurchaseToken":"T1"}}`)
	g, err := daracard.New(daracard.Config{MerchantID: key, TerminalID: "t", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(100), OrderID: "4"}); err != nil {
		t.Fatal(err)
	}

	// The signature of "t;4;1000", eight bytes, in base64 and then in base64 again.
	if got := server.Request(0).JSON(t)["SignData"]; got != "ODNGeEJjcC8vaENUTmN3dng0WENhdz09" {
		t.Errorf("SignData = %v, want two blocks", got)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(requestURL, http.StatusBadRequest, "text/plain", "the terminal is not valid")

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})

	if e := gatewaytest.Error(t, err, daracard.Name, gopay.OpPurchase); e.Message != "the terminal is not valid" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: daracard.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"resultCode":0,"resultMessage":"ok","IssuerRRN":"I1","AcquirerRRN":"A1"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"Token": {"T1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "I1" || receipt.Details["AcquirerRRN"] != "A1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"Token": "T1"}) {
		t.Errorf("request = %v", body)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"resultCode":-1,"resultMessage":"the token is not valid"}`)

	_, err := g.Verify(context.Background(), tx, nil)
	if e := gatewaytest.Error(t, err, daracard.Name, gopay.OpVerify); e.Code != "-1" || e.Message != "the token is not valid" {
		t.Errorf("error = %#v", e)
	}
	_, err = g.Verify(context.Background(), tx, url.Values{"Token": {"T2"}})
	if !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another token: error %v, want ErrMismatch", err)
	}
}

func TestName(t *testing.T) {
	if got := new(daracard.Gateway).Name(); got != daracard.Name {
		t.Errorf("Name() = %q, want %q", got, daracard.Name)
	}
}

var _ gopay.Gateway = (*daracard.Gateway)(nil)
