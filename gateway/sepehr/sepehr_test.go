package sepehr_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sepehr"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL  = "POST sepehr.shaparak.ir/V1/PeymentApi/GetToken"
	adviceURL = "POST sepehr.shaparak.ir/V1/PeymentApi/Advice"
)

func newGateway(t *testing.T) (*sepehr.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := sepehr.New(sepehr.Config{TerminalID: "T1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheTerminal(t *testing.T) {
	if _, err := sepehr.New(sepehr.Config{}); err == nil {
		t.Error("New without a terminal: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"Status":0,"Accesstoken":"the-token"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: sepehr.Name, ID: "the-token", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://sepehr.shaparak.ir:8080/Pay",
		Fields: map[string]string{"token": "the-token", "terminalID": "T1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	request := server.Request(0)
	wantForm := url.Values{"Amount": {"10000"}, "callbackURL": {"https://shop.test/back"}, "InvoiceID": {"42"},
		"TerminalID": {"T1"}, "Payload": {""}, "CellNumber": {"09121234567"}}
	if form := request.Form(t); !reflect.DeepEqual(form, wantForm) || request.URL != "https://sepehr.shaparak.ir:8081/V1/PeymentApi/GetToken" {
		t.Errorf("request to %s = %v, want %v", request.URL, form, wantForm)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, code := range map[string]string{
		`{"Status":-2,"Accesstoken":""}`:  "-2",
		`{"Status":0,"Accesstoken":""}`:   "0",
		`{"Status":-5,"Accesstoken":"x"}`: "-5",
	} {
		g, server := newGateway(t)
		server.JSON(tokenURL, http.StatusOK, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

		if e := gatewaytest.Error(t, err, sepehr.Name, gopay.OpPurchase); e.Code != code {
			t.Errorf("%s: error = %#v, want the code %s", answer, e, code)
		}
	}
}

var (
	tx       = gopay.Transaction{Gateway: sepehr.Name, ID: "the-token", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"respcode": {"0"}, "respmsg": {"ok"}, "invoiceid": {"42"}, "amount": {"10000"},
		"digitalreceipt": {"receipt-1"}, "rrn": {"rrn-1"}, "tracenumber": {"trace-1"}, "cardnumber": {"603799******1234"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(adviceURL, http.StatusOK, `{"Status":"Ok","ReturnId":"10000","Message":"ok"}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "rrn-1" || receipt.Card != "603799******1234" || receipt.Details["digitalreceipt"] != "receipt-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, url.Values{"digitalreceipt": {"receipt-1"}, "Tid": {"T1"}}) {
		t.Errorf("advice = %v", form)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		answer  string
		want    error
		code    string
		message string
	}{
		"canceled":          {params: url.Values{"respcode": {"-1"}}, want: gopay.ErrNotPaid, code: "-1", message: "تراکنش توسط خریدار کنسل شده است."},
		"of another order":  {params: url.Values{"respcode": {"0"}, "invoiceid": {"43"}, "digitalreceipt": {"receipt-1"}}, want: gopay.ErrMismatch},
		"of another amount": {params: url.Values{"respcode": {"0"}, "amount": {"9000"}, "digitalreceipt": {"receipt-1"}}, want: gopay.ErrMismatch},
		"no receipt":        {params: url.Values{"respcode": {"0"}}, want: gopay.ErrMissingData},
		"advised before":    {answer: `{"Status":"Duplicate","ReturnId":10000}`, want: gopay.ErrAlreadyVerified},
		"advised another":   {answer: `{"Status":"Ok","ReturnId":5000}`, want: gopay.ErrMismatch},
		"refused":           {answer: `{"Status":"NOk","ReturnId":-1,"Message":"not found"}`, code: "-1", message: "تراکنش پیدا نشد."},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(adviceURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, sepehr.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code || test.message != "" && e.Message != test.message {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "rrn-1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(sepehr.Gateway).Name(); got != sepehr.Name {
		t.Errorf("Name() = %q, want %q", got, sepehr.Name)
	}
}

var _ gopay.Gateway = (*sepehr.Gateway)(nil)
