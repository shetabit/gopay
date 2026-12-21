package parsian_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/parsian"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	saleURL    = "POST pec.shaparak.ir/NewIPGServices/Sale/SaleService.asmx"
	confirmURL = "POST pec.shaparak.ir/NewIPGServices/Confirm/ConfirmService.asmx"
)

func answer(operation, namespace, fields string) string {
	return `<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body>` +
		`<` + operation + `Response xmlns="` + namespace + `"><` + operation + `Result>` + fields + `</` + operation + `Result>` +
		`</` + operation + `Response></soap:Body></soap:Envelope>`
}

func sale(fields string) string {
	return answer("SalePaymentRequest", "https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService", fields)
}

func confirm(fields string) string {
	return answer("ConfirmPayment", "https://pec.Shaparak.ir/NewIPGServices/Confirm/ConfirmService", fields)
}

func newGateway(t *testing.T) (*parsian.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := parsian.New(parsian.Config{PIN: "PIN1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsThePIN(t *testing.T) {
	if _, err := parsian.New(parsian.Config{}); err == nil {
		t.Error("New without a pin: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Text(saleURL, http.StatusOK, "text/xml; charset=utf-8", sale(`<Token>123456</Token><Message>ok</Message><Status>0</Status>`))

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42", Description: "a book", Payer: gopay.Payer{Mobile: "9121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: parsian.Name, ID: "123456", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://pec.shaparak.ir/NewIPG/", Fields: map[string]string{"Token": "123456"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	request := server.Request(0)
	if got := request.Header.Get("SOAPAction"); got != `"https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService/SalePaymentRequest"` {
		t.Errorf("SOAPAction = %s", got)
	}
	wantBody := `<SalePaymentRequest xmlns="https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService"><requestData>` +
		`<LoginAccount>PIN1</LoginAccount><Amount>10000</Amount><OrderId>42</OrderId><CallBackUrl>https://shop.test/back</CallBackUrl>` +
		`<AdditionalData>a book</AdditionalData><Originator>09121234567</Originator></requestData></SalePaymentRequest>`
	if body := string(request.Body); !strings.Contains(body, wantBody) {
		t.Errorf("the request lacks %s:\n%s", wantBody, body)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string]string{
		`<Token>0</Token><Message>the pin is wrong</Message><Status>-126</Status>`: "کد شناسایی پذیرنده معتبر نمی باشد",
		`<Token>0</Token><Message>another error</Message><Status>-999</Status>`:    "another error",
	} {
		g, server := newGateway(t)
		server.Text(saleURL, http.StatusOK, "text/xml", sale(answer))

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

		if e := gatewaytest.Error(t, err, parsian.Name, gopay.OpPurchase); e.Message != want {
			t.Errorf("error = %#v, want the message %s", e, want)
		}
	}
}

var (
	tx       = gopay.Transaction{Gateway: parsian.Name, ID: "123456", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"Token": {"123456"}, "status": {"0"}, "OrderId": {"42"}, "RRN": {"789"}, "TerminalNo": {"T1"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.Text(confirmURL, http.StatusOK, "text/xml", confirm(`<Status>0</Status><RRN>789</RRN><CardNumberMasked>603799******1234</CardNumberMasked><Token>123456</Token>`))

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "789" || receipt.Card != "603799******1234" {
		t.Errorf("receipt = %+v", receipt)
	}
	wantBody := `<ConfirmPayment xmlns="https://pec.Shaparak.ir/NewIPGServices/Confirm/ConfirmService"><requestData>` +
		`<LoginAccount>PIN1</LoginAccount><Token>123456</Token></requestData></ConfirmPayment>`
	if body := string(server.Request(0).Body); !strings.Contains(body, wantBody) {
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
		"canceled":         {params: url.Values{"Token": {"123456"}, "status": {"-138"}}, want: gopay.ErrNotPaid, code: "-138"},
		"of another":       {params: url.Values{"Token": {"654321"}, "status": {"0"}}, want: gopay.ErrMismatch},
		"of another order": {params: url.Values{"Token": {"123456"}, "status": {"0"}, "OrderId": {"43"}}, want: gopay.ErrMismatch},
		"confirmed before": {answer: `<Status>-1533</Status><RRN>789</RRN><Token>123456</Token>`, want: gopay.ErrAlreadyVerified, code: "-1533"},
		"without its rrn":  {answer: `<Status>0</Status><RRN>0</RRN>`, code: "0"},
		"refused":          {answer: `<Status>-1540</Status><RRN>0</RRN>`, code: "-1540"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.Text(confirmURL, http.StatusOK, "text/xml", confirm(test.answer))
			}
			params := test.params
			if params == nil {
				params = callback
			}

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, parsian.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "789") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(parsian.Gateway).Name(); got != parsian.Name {
		t.Errorf("Name() = %q, want %q", got, parsian.Name)
	}
}

var _ gopay.Gateway = (*parsian.Gateway)(nil)
