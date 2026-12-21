package sizpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sizpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const serviceURL = "POST rt.sizpay.ir/KimiaIPGRouteService.asmx"

func answer(operation, result string) string {
	return `<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body>` +
		`<` + operation + `Response xmlns="https://rt.sizpay.ir"><` + operation + `Result>` + result + `</` + operation + `Result>` +
		`</` + operation + `Response></soap:Body></soap:Envelope>`
}

func newGateway(t *testing.T) (*sizpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := sizpay.New(sizpay.Config{
		MerchantID: "M1", TerminalID: "T1", Username: "U1", Password: "P1", SignData: "S1",
		CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := sizpay.New(sizpay.Config{MerchantID: "M1", TerminalID: "T1", Username: "U1"}); err == nil {
		t.Error("New without a password: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serviceURL, http.StatusOK, "text/xml; charset=utf-8", answer("GetToken2", `{"ResCod":"0","Message":"ok","Token":"token-1"}`))

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000), OrderID: "42", Description: "a book"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: sizpay.Name, ID: "token-1", OrderID: "42", Amount: gopay.Rials(10000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://rt.sizpay.ir/Route/Payment",
		Fields: map[string]string{"MerchantID": "M1", "TerminalID": "T1", "Token": "token-1", "SignData": "S1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	request := server.Request(0)
	if got := request.Header.Get("SOAPAction"); got != `"https://rt.sizpay.ir/GetToken2"` {
		t.Errorf("SOAPAction = %s", got)
	}
	wantBody := `<GetToken2 xmlns="https://rt.sizpay.ir"><MerchantID>M1</MerchantID><TerminalID>T1</TerminalID><Amount>10000</Amount>` +
		`<DocDate></DocDate><OrderID>42</OrderID><ReturnURL>https://shop.test/back</ReturnURL><ExtraInf>a book</ExtraInf>` +
		`<InvoiceNo>42</InvoiceNo><AppExtraInf></AppExtraInf><SignData>S1</SignData><UserName>U1</UserName><Password>P1</Password></GetToken2>`
	if body := string(request.Body); !strings.Contains(body, wantBody) {
		t.Errorf("the request lacks %s:\n%s", wantBody, body)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serviceURL, http.StatusOK, "text/xml", answer("GetToken2", `{"ResCod":"-1","Message":"the merchant is not valid","Token":""}`))

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(10000)})

	if e := gatewaytest.Error(t, err, sizpay.Name, gopay.OpPurchase); e.Code != "-1" || e.Message != "the merchant is not valid" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: sizpay.Name, ID: "token-1", OrderID: "42", Amount: gopay.Rials(10000)}
	callback = url.Values{"ResCod": {"0"}, "Token": {"token-1"}}
)

func confirmed(code, orderID, amount string) string {
	return answer("Confirm2", `{"ResCod":"`+code+`","Message":"done","CardNo":"6037****1234","TraceNo":"trace-1","TransNo":"77",`+
		`"OrderID":"`+orderID+`","RefNo":"ref-1","Amount":`+amount+`,"Token":"token-1"}`)
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serviceURL, http.StatusOK, "text/xml", confirmed("00", "42", "10000"))

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "ref-1" || receipt.Card != "6037****1234" || receipt.Details["TraceNo"] != "trace-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	request := server.Request(0)
	wantBody := `<Confirm2 xmlns="https://rt.sizpay.ir"><MerchantID>M1</MerchantID><TerminalID>T1</TerminalID><UserName>U1</UserName>` +
		`<Password>P1</Password><Token>token-1</Token><SignData>S1</SignData></Confirm2>`
	if body := string(request.Body); !strings.Contains(body, wantBody) || request.Header.Get("SOAPAction") != `"https://rt.sizpay.ir/Confirm2"` {
		t.Errorf("the request lacks %s:\n%s", wantBody, body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
		code   string
	}{
		"canceled":          {params: url.Values{"ResCod": {"-1"}, "Token": {"token-1"}}, want: gopay.ErrNotPaid, code: "-1"},
		"of another":        {params: url.Values{"ResCod": {"0"}, "Token": {"token-2"}}, want: gopay.ErrMismatch},
		"refused":           {answer: confirmed("-5", "42", "10000"), code: "-5"},
		"of another order":  {answer: confirmed("0", "43", "10000"), want: gopay.ErrMismatch},
		"of another amount": {answer: confirmed("0", "42", "5000"), want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.Text(serviceURL, http.StatusOK, "text/xml", test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, sizpay.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(sizpay.Gateway).Name(); got != sizpay.Name {
		t.Errorf("Name() = %q, want %q", got, sizpay.Name)
	}
}

var _ gopay.Gateway = (*sizpay.Gateway)(nil)
