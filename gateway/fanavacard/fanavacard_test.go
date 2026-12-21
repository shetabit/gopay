package fanavacard_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/fanavacard"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	mts        = "POST fcp.shaparak.ir/ref-payment/RestServices/mts/"
	tokenURL   = mts + "generateTokenWithNoSign/"
	verifyURL  = mts + "verifyMerchantTrans/"
	reverseURL = mts + "reverseMerchantTrans/"
)

var wsContext = map[string]any{"UserId": "U1", "Password": "P1"}

func newGateway(t *testing.T) (*fanavacard.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := fanavacard.New(fanavacard.Config{Username: "U1", Password: "P1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := fanavacard.New(fanavacard.Config{Username: "U1"}); err == nil {
		t.Error("New without a password: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"Result":"erSucceed","Token":"token-1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: fanavacard.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://fcp.shaparak.ir/_ipgw_//payment/",
		Fields: map[string]string{"token": "token-1", "language": "fa"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	wantBody := map[string]any{"WSContext": wsContext, "TransType": "EN_GOODS", "ReserveNum": "42", "Amount": float64(10000),
		"RedirectUrl": "https://shop.test/back"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"Result":"erAAS_InvalidUseridOrPass"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, fanavacard.Name, gopay.OpPurchase); e.Code != "erAAS_InvalidUseridOrPass" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: fanavacard.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"token": {"token-1"}, "ResNum": {"42"}, "RefNum": {"reference-1"}, "transactionAmount": {"10000"},
		"CustomerRefNum": {"customer-1"}, "CardMaskPan": {"6037****1234"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"Result":"erSucceed","Amount":10000}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "reference-1" || receipt.Card != "6037****1234" || receipt.Details["CustomerRefNum"] != "customer-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	want := map[string]any{"WSContext": wsContext, "Token": "token-1", "RefNum": "reference-1"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, want) {
		t.Errorf("verification = %v, want %v", body, want)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		answers map[string]string
		want    error
		code    string
	}{
		"of another":          {params: url.Values{"token": {"token-2"}}, want: gopay.ErrMismatch},
		"of another order":    {params: url.Values{"token": {"token-1"}, "ResNum": {"43"}}, want: gopay.ErrMismatch},
		"of another amount":   {params: url.Values{"token": {"token-1"}, "transactionAmount": {"5000"}, "RefNum": {"reference-1"}}, want: gopay.ErrMismatch},
		"without its amount":  {params: url.Values{"token": {"token-1"}, "RefNum": {"reference-1"}}, want: gopay.ErrMissingData},
		"without a reference": {params: url.Values{"token": {"token-1"}, "transactionAmount": {"10000"}}, want: gopay.ErrMissingData},
		"refused":             {answers: map[string]string{verifyURL: `{"Result":"erMts_InvalidToken"}`}, code: "erMts_InvalidToken"},
		"verified another amount": {
			answers: map[string]string{verifyURL: `{"Result":"erSucceed","Amount":5000}`, reverseURL: `{"Result":"erSucceed"}`},
			want:    gopay.ErrMismatch,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			for pattern, answer := range test.answers {
				server.JSON(pattern, http.StatusOK, answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, fanavacard.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if len(server.Requests()) != len(test.answers) {
				t.Errorf("%d requests, want %d", len(server.Requests()), len(test.answers))
			}
		})
	}
}

func TestRefund(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(reverseURL, http.StatusOK, `{"Result":"erSucceed"}`)
	paid := tx
	paid.ReferenceID = "reference-1"

	receipt, err := g.Refund(context.Background(), paid)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Transaction != paid {
		t.Errorf("receipt = %+v", receipt)
	}
	want := map[string]any{"WSContext": wsContext, "Token": "token-1", "RefNum": "reference-1"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, want) {
		t.Errorf("reversal = %v, want %v", body, want)
	}
	if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("refund without a reference: error %v, want ErrMissingData", err)
	}
}

func TestName(t *testing.T) {
	if got := new(fanavacard.Gateway).Name(); got != fanavacard.Name {
		t.Errorf("Name() = %q, want %q", got, fanavacard.Name)
	}
}

var (
	_ gopay.Gateway  = (*fanavacard.Gateway)(nil)
	_ gopay.Refunder = (*fanavacard.Gateway)(nil)
)
