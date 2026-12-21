package payping_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/payping"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	payURL    = "POST api.payping.ir/v3/pay/{$}"
	verifyURL = "POST api.payping.ir/v3/pay/verify/{$}"
)

func newGateway(t *testing.T) (*payping.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := payping.New(payping.Config{Token: "T0", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheToken(t *testing.T) {
	if _, err := payping.New(payping.Config{}); err == nil {
		t.Error("New without a token: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(payURL, http.StatusOK, `{"paymentCode":"P1","url":"https://api.payping.ir/v3/pay/start/P1","amount":1500}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "a book",
		Payer: gopay.Payer{Name: "Ali", Mobile: "+989121234567", Email: "ali@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: payping.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://api.payping.ir/v3/pay/start/P1" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"amount": float64(1500), "returnUrl": "https://shop.test/back", "payerIdentity": "09121234567",
		"payerName": "Ali", "description": "a book", "clientRefId": "42",
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer T0" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseIdentifiesThePayerByEmailWithoutAMobile(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(payURL, http.StatusOK, `{"paymentcode":"P1"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), Payer: gopay.Payer{Email: "ali@example.com"}})
	if err != nil {
		t.Fatal(err)
	}

	if got := server.Request(0).JSON(t)["payerIdentity"]; got != "ali@example.com" {
		t.Errorf("payerIdentity = %v", got)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(payURL,
		gatewaytest.Answer{Status: http.StatusBadRequest, Body: `{"metaData":{"code":11,"errors":[{"message":"amount is low"},{"message":"bad url"}]}}`},
		gatewaytest.Answer{Status: http.StatusServiceUnavailable, ContentType: "text/html", Body: `<html>down</html>`},
	)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if e := gatewaytest.Error(t, err, payping.Name, gopay.OpPurchase); e.Code != "11" || e.Message != "amount is low | bad url" {
		t.Errorf("error = %#v", e)
	}

	_, err = g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if e := gatewaytest.Error(t, err, payping.Name, gopay.OpPurchase); e.Code != "503" || e.Message != "سرور درگاه پرداخت در حال حاضر قادر به پاسخگویی نمی باشد" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: payping.Name, ID: "P1", OrderID: "42", Amount: gopay.Tomans(1500)}
	callback = url.Values{"data": {`{"paymentRefId":555,"paymentCode":"P1","clientRefId":"42","amount":1500}`}}
)

func TestVerify(t *testing.T) {
	for name, params := range map[string]url.Values{"data": callback, "refid": {"refid": {"555"}}} {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			server.JSON(verifyURL, http.StatusOK, `{"amount":1500,"cardNumber":"6037****7890","cardHashPan":"H1","clientRefId":"42","paymentRefId":555}`)

			receipt, err := g.Verify(context.Background(), tx, params)
			if err != nil {
				t.Fatal(err)
			}

			if receipt.ReferenceID != "555" || receipt.Card != "6037****7890" || receipt.Details["cardHashPan"] != "H1" {
				t.Errorf("receipt = %+v", receipt)
			}
			wantBody := map[string]any{"paymentRefId": float64(555), "paymentCode": "P1", "amount": float64(1500)}
			if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
				t.Errorf("request = %v", body)
			}
		})
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		status int
		answer string
		want   error
		code   string
	}{
		"without a reference": {params: url.Values{}, want: gopay.ErrMissingData},
		"of another":          {params: url.Values{"data": {`{"paymentRefId":555,"paymentCode":"P9"}`}}, want: gopay.ErrMismatch},
		"verified before":     {status: http.StatusConflict, answer: `{"metaData":{"code":110,"errors":[{"message":"verified"}]}}`, want: gopay.ErrAlreadyVerified, code: "110"},
		"in process":          {status: http.StatusAccepted, answer: `{}`, want: gopay.ErrPending, code: "202"},
		"of another amount":   {status: http.StatusOK, answer: `{"amount":900,"paymentRefId":555}`, want: gopay.ErrMismatch},
		"refused":             {status: http.StatusBadRequest, answer: `{"metaData":{"code":15,"errors":[{"message":"not paid"}]}}`, code: "15"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, test.status, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, payping.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(payping.Gateway).Name(); got != payping.Name {
		t.Errorf("Name() = %q, want %q", got, payping.Name)
	}
}

var _ gopay.Gateway = (*payping.Gateway)(nil)
