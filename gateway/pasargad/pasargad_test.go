package pasargad_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/pasargad"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	api        = "POST pep.shaparak.ir/dorsa1/"
	tokenURL   = api + "token/getToken"
	purchase   = api + "api/payment/purchase"
	inquiryURL = api + "api/payment/payment-inquiry"
	confirmURL = api + "api/payment/confirm-transactions"
)

func newGateway(t *testing.T) (*pasargad.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(tokenURL, http.StatusOK, `{"resultCode":0,"resultMsg":"ok","token":"AT1"}`)
	g, err := pasargad.New(pasargad.Config{
		Username: "U1", Password: "P1", TerminalNumber: "T1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pasargad.SetNow(g, func() time.Time { return time.Date(2026, 12, 20, 6, 4, 5, 0, time.UTC) })
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := pasargad.New(pasargad.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a terminal: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchase, http.StatusOK, `{"resultCode":0,"data":{"urlId":"url-id-1","url":"https://pep.shaparak.ir/dorsa2/url-id-1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: pasargad.Name, ID: "42", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://pep.shaparak.ir/dorsa2/url-id-1" {
		t.Errorf("redirect = %+v", r)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"username": "U1", "password": "P1"}) {
		t.Errorf("token request = %v", body)
	}
	request := server.Request(1)
	wantBody := map[string]any{
		"invoice": "42", "invoiceDate": "2026/12/20 09:34:05", "amount": float64(10000), "serviceCode": float64(8),
		"terminalNumber": "T1", "callbackApi": "https://shop.test/back",
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer AT1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchase, http.StatusOK, `{"resultCode":13028,"resultMsg":"bad callback"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, pasargad.Name, gopay.OpPurchase); e.Code != "13028" || e.Message != "آدرس کالبک نامعتبر است" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: pasargad.Name, ID: "42", OrderID: "42", Amount: gopay.Tomans(1000)}

func inquiry(status, amount string) string {
	return `{"resultCode":0,"data":{"status":` + status + `,"amount":` + amount + `,"url":"url-id-1",` +
		`"transactionId":"transaction-1","trackId":"track-1","referenceNumber":"reference-1"}}`
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(inquiryURL, http.StatusOK, inquiry("0", "10000"))
	server.JSON(confirmURL, http.StatusOK, `{"resultCode":0,"data":{"maskedCardNumber":"6037****1234"}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"invoiceId": {"42"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "transaction-1" || receipt.Card != "6037****1234" ||
		receipt.Details["trackId"] != "track-1" || receipt.Details["referenceNumber"] != "reference-1" || receipt.Details["url"] != "url-id-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(1).JSON(t); !reflect.DeepEqual(body, map[string]any{"invoiceId": "42"}) {
		t.Errorf("inquiry = %v", body)
	}
	if body := server.Request(3).JSON(t); !reflect.DeepEqual(body, map[string]any{"invoice": "42", "urlId": "url-id-1"}) {
		t.Errorf("confirmation = %v", body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		inquiry string
		want    error
		code    string
	}{
		"of another":        {params: url.Values{"invoiceId": {"43"}}, want: gopay.ErrMismatch},
		"without its id":    {params: url.Values{}, want: gopay.ErrMismatch},
		"not paid":          {inquiry: `{"resultCode":0,"data":{"status":13022}}`, want: gopay.ErrNotPaid, code: "13022"},
		"confirmed before":  {inquiry: inquiry("13029", "10000"), want: gopay.ErrAlreadyVerified, code: "13029"},
		"of another amount": {inquiry: inquiry("0", "5000"), want: gopay.ErrMismatch},
		"refused":           {inquiry: `{"resultCode":13016,"resultMsg":"not found"}`, code: "13016"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.inquiry != "" {
				server.JSON(inquiryURL, http.StatusOK, test.inquiry)
			}
			params := test.params
			if params == nil {
				params = url.Values{"invoiceId": {"42"}}
			}

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, pasargad.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "transaction-1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(pasargad.Gateway).Name(); got != pasargad.Name {
		t.Errorf("Name() = %q, want %q", got, pasargad.Name)
	}
}

var _ gopay.Gateway = (*pasargad.Gateway)(nil)
