package omidpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/omidpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL  = "POST ref.sayancard.ir/ref-payment/RestServices/mts/generateTokenWithNoSign/"
	verifyURL = "POST ref.sayancard.ir/ref-payment/RestServices/mts/verifyMerchantTrans/"
)

func newGateway(t *testing.T) (*omidpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := omidpay.New(omidpay.Config{
		Username: "U1", Password: "P1", MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := omidpay.New(omidpay.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"Result":"erSucceed","Token":"T1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: omidpay.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{
		Method: http.MethodPost, URL: "https://say.shaparak.ir/_ipgw_/MainTemplate/payment/",
		Fields: map[string]string{"token": "T1", "language": "fa"},
	}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v", checkout.Redirect)
	}
	wantBody := map[string]any{
		"WSContext": map[string]any{"UserId": "U1", "Password": "P1"}, "TransType": "EN_GOODS", "ReserveNum": "42",
		"MerchantId": "M1", "Amount": float64(15000), "RedirectUrl": "https://shop.test/back",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"Result":"erAAS_InvalidUseridOrPass"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, omidpay.Name, gopay.OpPurchase); e.Code != "erAAS_InvalidUseridOrPass" || e.Message != "کد کاربری یا رمز صحیح نمی باشد." {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: omidpay.Name, ID: "T1", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"Result":"erSucceed","RefNum":"R1"}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"token": {"T1"}, "RefNum": {"R1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"WSContext": map[string]any{"UserId": "U1", "Password": "P1"}, "Token": "T1", "RefNum": "R1"}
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
		{"not paid", url.Values{"token": {"T1"}}, "", gopay.ErrNotPaid},
		{"another token", url.Values{"token": {"T2"}, "RefNum": {"R1"}}, "", gopay.ErrMismatch},
		{"refused", url.Values{"RefNum": {"R1"}}, `{"Result":"erMts_InvalidToken"}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, omidpay.Name, gopay.OpVerify)
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(omidpay.Gateway).Name(); got != omidpay.Name {
		t.Errorf("Name() = %q, want %q", got, omidpay.Name)
	}
}

var _ gopay.Gateway = (*omidpay.Gateway)(nil)
