package sadad_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sadad"
	"github.com/shetabit/gopay/internal/gatewaytest"
	"github.com/shetabit/gopay/internal/kit"
)

const (
	requestURL  = "POST sadad.shaparak.ir/api/v0/Request/PaymentRequest"
	identityURL = "POST sadad.shaparak.ir/api/v0/PaymentByIdentity/PaymentRequest"
	multiURL    = "POST sadad.shaparak.ir/VPG/api/v0/PaymentByMultiIdentityRequest"
	verifyURL   = "POST sadad.shaparak.ir/VPG/api/v0/Advice/Verify"
)

var key = base64.StdEncoding.EncodeToString([]byte("123456789012345678901234"))

func newGateway(t *testing.T) (*sadad.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := sadad.New(sadad.Config{
		MerchantID: "M1", TerminalID: "terminal-1", Key: key, CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	sadad.SetNow(g, func() time.Time { return time.Date(2026, 3, 1, 14, 5, 9, 0, kit.Tehran) })
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	for _, cfg := range []sadad.Config{
		{TerminalID: "terminal-1", Key: key},
		{MerchantID: "M1", Key: key},
		{MerchantID: "M1", TerminalID: "terminal-1"},
		{MerchantID: "M1", TerminalID: "terminal-1", Key: "not a key"},
		{MerchantID: "M1", TerminalID: "terminal-1", Key: base64.StdEncoding.EncodeToString([]byte("short"))},
	} {
		if _, err := sadad.New(cfg); err == nil {
			t.Errorf("New(%+v): no error", cfg)
		}
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"ResCode":0,"Token":"T1","Description":"ok"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: sadad.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://sadad.shaparak.ir/Purchase", Fields: map[string]string{"Token": "T1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	wantBody := map[string]any{
		"MerchantId": "M1", "ReturnUrl": "https://shop.test/back", "LocalDateTime": "03/01/2026 2:05:09 pm",
		"SignData": "8fAo+mG40x7YMLFLfcGotEuXvRcQEl/9", "TerminalId": "terminal-1", "Amount": float64(15000),
		"OrderId": float64(42), "additionalData": "payment using sadad", "UserId": "09121234567",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseByIdentity(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(identityURL, http.StatusOK, `{"ResCode":0,"Token":"T1"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Options: []gopay.Option{sadad.PaymentIdentity("ID1")},
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := server.Request(0).JSON(t)["PaymentIdentity"]; got != "ID1" {
		t.Errorf("PaymentIdentity = %v", got)
	}
}

func TestPurchaseByMultiIdentity(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(multiURL, http.StatusOK, `{"ResCode":0,"Token":"T1"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Options: []gopay.Option{sadad.MultiIdentity{
			{IBAN: "IR01", Amount: gopay.Tomans(1000), PaymentIdentity: "ID1"},
			{IBAN: "IR02", Amount: gopay.Tomans(500), PaymentIdentity: "ID2"},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]any{"MultiIdentityRows": []any{
		map[string]any{"IbanNumber": "IR01", "Amount": float64(10000), "PaymentIdentity": "ID1"},
		map[string]any{"IbanNumber": "IR02", "Amount": float64(5000), "PaymentIdentity": "ID2"},
	}}
	if got := server.Request(0).JSON(t)["MultiIdentityData"]; !reflect.DeepEqual(got, want) {
		t.Errorf("MultiIdentityData = %v\nwant %v", got, want)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"ResCode":-1,"Description":"the terminal is wrong"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, sadad.Name, gopay.OpPurchase); e.Code != "-1" || e.Message != "the terminal is wrong" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: sadad.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"ResCode":0,"Amount":15000,"Description":"ok","RetrivalRefNo":"RRN1",
		"SystemTraceNo":"S1","OrderId":42}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"ResCode": {"0"}, "token": {"T1"}, "OrderId": {"42"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "S1" || receipt.Details["RetrivalRefNo"] != "RRN1" {
		t.Errorf("receipt = %+v", receipt)
	}
	// printf T1 | openssl enc -des-ede3 -K <the key in hex> -nosalt | base64
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"Token": "T1", "SignData": "iCNGXnvzaxQ="}) {
		t.Errorf("request = %v", body)
	}
}

func TestVerifySignsAWholeBlockWithABlockOfPadding(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"ResCode":0,"Amount":15000,"SystemTraceNo":"S1","OrderId":42}`)
	whole := tx
	whole.ID = "12345678"

	if _, err := g.Verify(context.Background(), whole, url.Values{"ResCode": {"0"}, "token": {"12345678"}, "OrderId": {"42"}}); err != nil {
		t.Fatal(err)
	}

	if got := server.Request(0).JSON(t)["SignData"]; got != "HdUJNbcCCEuTNcwvx4XCaw==" {
		t.Errorf("SignData = %v, want two blocks", got)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"not paid", url.Values{"ResCode": {"-1"}}, "", gopay.ErrNotPaid},
		{"another token", url.Values{"ResCode": {"0"}, "token": {"T2"}}, "", gopay.ErrMismatch},
		{"refused", url.Values{"ResCode": {"0"}}, `{"ResCode":1103}`, nil},
		{"another amount", url.Values{"ResCode": {"0"}}, `{"ResCode":0,"Amount":1000,"SystemTraceNo":"S1","OrderId":42}`, gopay.ErrMismatch},
		{"another order", url.Values{"ResCode": {"0"}}, `{"ResCode":0,"Amount":15000,"SystemTraceNo":"S1","OrderId":43}`, gopay.ErrMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, sadad.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(sadad.Gateway).Name(); got != sadad.Name {
		t.Errorf("Name() = %q, want %q", got, sadad.Name)
	}
}

var _ gopay.Gateway = (*sadad.Gateway)(nil)
