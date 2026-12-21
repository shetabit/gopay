package panapal_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/panapal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST paanapardakht.com/webservice/rest/PaymentRequest"
	verifyURL  = "POST paanapardakht.com/webservice/rest/PaymentVerification"
)

func newGateway(t *testing.T) (*panapal.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := panapal.New(panapal.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := panapal.New(panapal.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(requestURL, http.StatusOK, `{"Status":100,"Authority":"A1","Message":"ok"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount:      gopay.Tomans(2500),
		OrderID:     "42",
		Description: "order 42",
		Payer:       gopay.Payer{Name: "Ali", Mobile: "+989121234567", Email: "ali@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: panapal.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(2500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://paanapardakht.com/startPay/A1" {
		t.Errorf("redirect = %+v", r)
	}
	wantBody := map[string]any{
		"MerchantID": "M1", "Amount": float64(2500), "InvoiceID": "42", "Description": "order 42",
		"FullName": "Ali", "Email": "ali@example.com", "Mobile": "09121234567", "CallbackURL": "https://shop.test/back",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseFails(t *testing.T) {
	tests := []struct {
		name, body, code, message string
	}{
		{"known code", `{"Status":-5,"Message":"min amount"}`, "-5", "حداقل مبلغ قابل پرداخت 2,000 تومان می‌باشد"},
		{"unknown code", `{"Status":-99,"Message":"something else"}`, "-99", "something else"},
		{"no authority", `{"Status":100}`, "", "the answer of the gateway has no authority"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			server.JSON(requestURL, http.StatusOK, tt.body)

			_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

			gatewayErr := gatewaytest.Error(t, err, panapal.Name, gopay.OpPurchase)
			if gatewayErr.Code != tt.code || gatewayErr.Message != tt.message && gatewayErr.Err.Error() != tt.message {
				t.Errorf("error = %#v, want code %q and message %q", gatewayErr, tt.code, tt.message)
			}
		})
	}
}

func TestPurchaseTakesWholeTomansOnly(t *testing.T) {
	g, _ := newGateway(t)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(15)}); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("error = %v, want ErrInvalidAmount", err)
	}
}

var (
	tx       = gopay.Transaction{Gateway: panapal.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(2500)}
	callback = url.Values{"PaymentStatus": {"OK"}, "Authority": {"A1"}, "InvoiceID": {"42"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"Status":100,"RefID":"R1","InvoiceID":"42","Amount":2500,
		"MaskCardNumber":"6037-99**-****-1234","PaymentTime":"1404/01/01 10:00","BuyerIP":"1.2.3.4"}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	want := tx
	want.ReferenceID = "R1"
	if receipt.Transaction != want || receipt.Card != "6037-99**-****-1234" || receipt.Details["BuyerIP"] != "1.2.3.4" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := map[string]any{"MerchantID": "M1", "Authority": "A1", "Amount": float64(2500)}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := []struct {
		name   string
		params url.Values
		body   string
		want   error
	}{
		{"canceled", url.Values{"PaymentStatus": {"NOK"}, "Authority": {"A1"}}, "", gopay.ErrNotPaid},
		{"another authority", url.Values{"PaymentStatus": {"OK"}, "Authority": {"A2"}}, "", gopay.ErrMismatch},
		{"not paid", callback, `{"Status":-15}`, gopay.ErrNotPaid},
		{"another amount", callback, `{"Status":100,"RefID":"R1","Amount":2000}`, gopay.ErrMismatch},
		{"another invoice", callback, `{"Status":100,"RefID":"R1","InvoiceID":"43"}`, gopay.ErrMismatch},
		{"verified before", callback, `{"Status":101,"RefID":"R1"}`, gopay.ErrAlreadyVerified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t)
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			_, err := g.Verify(context.Background(), tx, tt.params)

			gatewaytest.Error(t, err, panapal.Name, gopay.OpVerify)
			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(panapal.Gateway).Name(); got != panapal.Name {
		t.Errorf("Name() = %q, want %q", got, panapal.Name)
	}
}

var _ gopay.Gateway = (*panapal.Gateway)(nil)
