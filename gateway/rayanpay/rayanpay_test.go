package rayanpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/rayanpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL = "POST pms.rayanpay.com/api/v1/auth/token/generate"
	startURL = "POST pms.rayanpay.com/api/v1/ipg/payment/start"
	parseURL = "POST pms.rayanpay.com/api/v1/ipg/payment/response/parse"
)

func newGateway(t *testing.T) (*rayanpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.Text(tokenURL, http.StatusOK, "text/plain", "the-token")
	g, err := rayanpay.New(rayanpay.Config{ClientID: "C1", Username: "U1", Password: "P1", CallbackURL: "https://shop.test/back?shop=1", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := rayanpay.New(rayanpay.Config{ClientID: "C1", Username: "U1"}); err == nil {
		t.Error("New without a password: no error")
	}
}

var invoice = gopay.Invoice{Amount: gopay.Tomans(2000), OrderID: "42", Payer: gopay.Payer{Mobile: "09121112233"}}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(startURL, http.StatusOK, `{"bankRedirectHtml":"<form id=\"f\" action=\"https://bpm.shaparak.ir/pgwchannel/startpay.mellat\" method=\"post\">`+
		`<input type=\"hidden\" name=\"RefId\" value=\"ref-id-1\"/><input type='hidden' name='x_GateChanged' value='0'></form>"}`)

	checkout, err := g.Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	tx := checkout.Transaction
	if tx.Gateway != rayanpay.Name || tx.ID == "" || tx.OrderID != "42" || tx.Amount != invoice.Amount {
		t.Errorf("transaction = %+v", tx)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://bpm.shaparak.ir/pgwchannel/startpay.mellat",
		Fields: map[string]string{"RefId": "ref-id-1", "x_GateChanged": "0"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"clientId": "C1", "userName": "U1", "password": "P1"}) {
		t.Errorf("token request = %v", body)
	}
	start := server.Request(1)
	body := start.JSON(t)
	if start.Header.Get("Authorization") != "Bearer the-token" || body["referenceId"] == nil {
		t.Errorf("start = %v with %q", body, start.Header.Get("Authorization"))
	}
	callback, _ := url.Parse(body["callbackUrl"].(string))
	wantQuery := url.Values{"shop": {"1"}, "referenceId": {tx.ID}, "price": {"20000"}, "mobile": {"989121112233"}}
	if callback.Host != "shop.test" || !reflect.DeepEqual(callback.Query(), wantQuery) {
		t.Errorf("callback = %s, want the query %v", callback, wantQuery)
	}
	delete(body, "referenceId")
	delete(body, "callbackUrl")
	want := map[string]any{"amount": float64(20000), "msisdn": "989121112233", "gatewayId": float64(100), "gateSwitchingAllowed": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("start = %v, want %v", body, want)
	}
}

func TestPurchaseFallsBackToMellat(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(startURL, http.StatusOK, `{"bankRedirectHtml":"<input name=\"RefId\" value=\"ref-id-1\">"}`)

	checkout, err := g.Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://bpm.shaparak.ir/pgwchannel/startpay.mellat",
		Fields: map[string]string{"RefId": "ref-id-1", "x_GateChanged": "0"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
}

func TestPurchaseFails(t *testing.T) {
	tests := map[string]struct {
		invoice gopay.Invoice
		status  int
		answer  string
		want    error
		code    string
	}{
		"without a mobile":  {invoice: gopay.Invoice{Amount: gopay.Tomans(2000)}, want: gopay.ErrMissingData},
		"of a small amount": {invoice: gopay.Invoice{Amount: gopay.Tomans(1000), Payer: invoice.Payer}, want: gopay.ErrInvalidAmount},
		"refused":           {invoice: invoice, status: 601, answer: `{"error":"payment failed"}`, code: "601"},
		"without a ref id":  {invoice: invoice, status: 200, answer: `{"bankRedirectHtml":"<form></form>"}`},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			server := gatewaytest.NewServer(t)
			g, err := rayanpay.New(rayanpay.Config{ClientID: "C1", Username: "U1", Password: "P1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
			if err != nil {
				t.Fatal(err)
			}
			if test.answer != "" {
				server.Text(tokenURL, http.StatusOK, "text/plain", "the-token")
				server.JSON(startURL, test.status, test.answer)
			}

			_, err = g.Purchase(context.Background(), test.invoice)

			e := gatewaytest.Error(t, err, rayanpay.Name, gopay.OpPurchase)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

var (
	tx       = gopay.Transaction{Gateway: rayanpay.Name, ID: "1234567", OrderID: "42", Amount: gopay.Tomans(2000)}
	callback = url.Values{"referenceId": {"1234567"}, "price": {"20000"}, "mobile": {"989121112233"}, "RefId": {"ref-id-1"}, "ResCode": {"0"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(parseURL, http.StatusOK, `{"paymentId":"pay-1","hashedBankCardNumber":"H1","endDate":"2026-12-21T10:00:00","amount":20000}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "pay-1" || receipt.Details["hashedBankCardNumber"] != "H1" || receipt.Details["endDate"] == "" {
		t.Errorf("receipt = %+v", receipt)
	}
	parse := server.Request(1)
	want := map[string]any{"referenceId": float64(1234567), "content": "RefId=ref-id-1&ResCode=0"}
	if body := parse.JSON(t); !reflect.DeepEqual(body, want) || parse.Header.Get("Authorization") != "Bearer the-token" {
		t.Errorf("parse = %v, want %v", body, want)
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
		"of another":          {params: url.Values{"referenceId": {"7654321"}}, want: gopay.ErrMismatch},
		"not paid":            {status: 601, answer: `{}`, want: gopay.ErrNotPaid, code: "601"},
		"in an unknown state": {status: 600, answer: `{}`, want: gopay.ErrPending, code: "600"},
		"not found":           {status: 602, answer: `{}`, code: "602"},
		"of another amount":   {status: 200, answer: `{"paymentId":"pay-1","amount":10000}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			server := gatewaytest.NewServer(t)
			g, err := rayanpay.New(rayanpay.Config{ClientID: "C1", Username: "U1", Password: "P1", HTTPClient: server.Client()})
			if err != nil {
				t.Fatal(err)
			}
			if test.answer != "" {
				server.Text(tokenURL, http.StatusOK, "text/plain", "the-token")
				server.JSON(parseURL, test.status, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err = g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, rayanpay.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestTheTokenMayBeJSON(t *testing.T) {
	for _, answer := range []string{`{"accessToken":"the-token"}`, `"the-token"`} {
		server := gatewaytest.NewServer(t)
		server.JSON(tokenURL, http.StatusOK, answer)
		server.JSON(parseURL, http.StatusOK, `{"paymentId":"pay-1"}`)
		g, _ := rayanpay.New(rayanpay.Config{ClientID: "C1", Username: "U1", Password: "P1", HTTPClient: server.Client()})

		if _, err := g.Verify(context.Background(), tx, callback); err != nil {
			t.Fatal(err)
		}

		if got := server.Request(1).Header.Get("Authorization"); got != "Bearer the-token" {
			t.Errorf("%s: Authorization = %s", answer, got)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(rayanpay.Gateway).Name(); got != rayanpay.Name {
		t.Errorf("Name() = %q, want %q", got, rayanpay.Name)
	}
}

var _ gopay.Gateway = (*rayanpay.Gateway)(nil)
