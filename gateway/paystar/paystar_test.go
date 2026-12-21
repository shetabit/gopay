package paystar_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/paystar"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	createURL = "POST core.paystar.ir/api/pardakht/create/"
	verifyURL = "POST core.paystar.ir/api/pardakht/verify/"
)

func newGateway(t *testing.T) (*paystar.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := paystar.New(paystar.Config{
		GatewayID: "G1", SignKey: "S1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func sign(text string) string {
	mac := hmac.New(sha512.New, []byte("S1"))
	mac.Write([]byte(text))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := paystar.New(paystar.Config{GatewayID: "G1"}); err == nil {
		t.Error("New without a sign key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(createURL, http.StatusOK, `{"status":1,"data":{"ref_num":"R1","token":"T1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "09121234567", Email: "payer@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: paystar.Name, ID: "R1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://core.paystar.ir/api/pardakht/payment/", Fields: map[string]string{"token": "T1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"amount": float64(15000), "order_id": "42", "mail": "payer@example.com", "phone": "09121234567",
		"description": "payment using paystar", "callback": "https://shop.test/back",
		"sign": sign("15000#42#https://shop.test/back"),
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer G1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(createURL, http.StatusOK, `{"status":-2,"message":"gateway is not active"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, paystar.Name, gopay.OpPurchase); e.Code != "-2" || e.Message != "درگاه فعال نیست" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: paystar.Name, ID: "R1", OrderID: "42", Amount: gopay.Tomans(1500)}
	callback = url.Values{"status": {"1"}, "ref_num": {"R1"}, "card_number": {"603799******7890"}, "tracking_code": {"C1"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"status":1,"data":{"price":15000,"ref_num":"R1","card_number":"603799******7890"}}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "C1" || receipt.Card != "603799******7890" || receipt.Details["ref_num"] != "R1" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{
		"amount": float64(15000), "ref_num": "R1", "tracking_code": "C1",
		"sign": sign("15000#R1#603799******7890#C1"),
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"not paid", url.Values{"status": {"-98"}, "ref_num": {"R1"}}, "", gopay.ErrNotPaid},
		{"another payment", url.Values{"ref_num": {"R2"}, "tracking_code": {"C1"}}, "", gopay.ErrMismatch},
		{"verified before", callback, `{"status":-6}`, gopay.ErrAlreadyVerified},
		{"refused", callback, `{"status":-9}`, gopay.ErrNotPaid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			receipt, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, paystar.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if (receipt != nil) != (tt.want == gopay.ErrAlreadyVerified) {
				t.Errorf("receipt = %+v", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(paystar.Gateway).Name(); got != paystar.Name {
		t.Errorf("Name() = %q, want %q", got, paystar.Name)
	}
}

var _ gopay.Gateway = (*paystar.Gateway)(nil)
