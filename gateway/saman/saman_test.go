package saman_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/saman"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	initURL      = "POST sep.shaparak.ir/Payments/InitPayment.asmx"
	referenceURL = "POST sep.shaparak.ir/payments/referencepayment.asmx"
)

func envelope(operation, result string) string {
	return `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/"><soapenv:Body>` +
		`<ns1:` + operation + `Response xmlns:ns1="urn:Foo"><result>` + result + `</result></ns1:` + operation + `Response>` +
		`</soapenv:Body></soapenv:Envelope>`
}

func newGateway(t *testing.T, password string) (*saman.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := saman.New(saman.Config{MerchantID: "M1", Password: password, CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := saman.New(saman.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, "")
	server.Text(initURL, http.StatusOK, "text/xml", envelope("RequestToken", "the-token"))

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: saman.Name, ID: "42", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://sep.shaparak.ir/payment.aspx",
		Fields: map[string]string{"Token": "the-token", "RedirectUrl": "https://shop.test/back"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	body := string(server.Request(0).Body)
	for _, want := range []string{
		`<ns:RequestToken xmlns:ns="urn:Foo" soap:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">`,
		`<TermID xsi:type="xsd:string">M1</TermID><ResNum xsi:type="xsd:string">42</ResNum><TotalAmount xsi:type="xsd:long">10000</TotalAmount>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the request lacks %s:\n%s", want, body)
		}
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, "")
	server.Text(initURL, http.StatusOK, "text/xml", envelope("RequestToken", "-18"))

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, saman.Name, gopay.OpPurchase); e.Code != "-18" || e.Message != "IP Address فروشنده نا‌معتبر است." {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: saman.Name, ID: "42", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"State": {"OK"}, "ResNum": {"42"}, "RefNum": {"R1"}, "TraceNo": {"T1"}, "RRN": {"N1"}, "SecurePan": {"6037****1234"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t, "")
	server.Text(referenceURL, http.StatusOK, "text/xml", envelope("verifyTransaction", "10000.0"))

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "R1" || receipt.Card != "6037****1234" || receipt.Details["TraceNo"] != "T1" || receipt.Details["RRN"] != "N1" {
		t.Errorf("receipt = %+v", receipt)
	}
	want := `<String_1 xsi:type="xsd:string">R1</String_1><String_2 xsi:type="xsd:string">M1</String_2>`
	if body := string(server.Request(0).Body); !strings.Contains(body, want) || !strings.Contains(body, "<ns:verifyTransaction") {
		t.Errorf("the request lacks %s:\n%s", want, body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		result string
		want   error
		code   string
	}{
		"canceled":            {params: url.Values{"State": {"Canceled By User"}, "ResNum": {"42"}}, want: gopay.ErrNotPaid, code: "Canceled By User"},
		"of another":          {params: url.Values{"State": {"OK"}, "ResNum": {"43"}, "RefNum": {"R1"}}, want: gopay.ErrMismatch, code: "-101"},
		"without a reference": {params: url.Values{"State": {"OK"}, "ResNum": {"42"}}, want: gopay.ErrMissingData},
		"reversed":            {result: "-6", want: gopay.ErrNotPaid, code: "-6"},
		"refused":             {result: "-4", code: "-4"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, "")
			if test.result != "" {
				server.Text(referenceURL, http.StatusOK, "text/xml", envelope("verifyTransaction", test.result))
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, saman.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestVerifyReversesAPaymentOfAnotherAmount(t *testing.T) {
	g, server := newGateway(t, "P1")
	server.Sequence(referenceURL,
		gatewaytest.Answer{Status: http.StatusOK, ContentType: "text/xml", Body: envelope("verifyTransaction", "9000.0")},
		gatewaytest.Answer{Status: http.StatusOK, ContentType: "text/xml", Body: envelope("reverseTransaction1", "1")},
	)

	_, err := g.Verify(context.Background(), tx, callback)

	if e := gatewaytest.Error(t, err, saman.Name, gopay.OpVerify); !errors.Is(err, gopay.ErrMismatch) || e.Code != "-100" {
		t.Errorf("error = %#v, want ErrMismatch", e)
	}
	want := `<String_1 xsi:type="xsd:string">R1</String_1><String_2 xsi:type="xsd:string">M1</String_2>` +
		`<String_3 xsi:type="xsd:string">P1</String_3><Double_4 xsi:type="xsd:double">9000</Double_4>`
	if body := string(server.Request(1).Body); !strings.Contains(body, want) || !strings.Contains(body, "<ns:reverseTransaction1") {
		t.Errorf("the reversal lacks %s:\n%s", want, body)
	}
}

func TestRefund(t *testing.T) {
	verified := tx
	verified.ReferenceID = "R1"
	g, server := newGateway(t, "P1")
	server.Text(referenceURL, http.StatusOK, "text/xml", envelope("reverseTransaction1", "1"))

	if _, err := g.Refund(context.Background(), verified); err != nil {
		t.Fatal(err)
	}
	if _, err := g.RefundPartially(context.Background(), verified, gopay.Tomans(400)); err != nil {
		t.Fatal(err)
	}

	for i, amount := range []string{"10000", "4000"} {
		if body := string(server.Request(i).Body); !strings.Contains(body, `<Double_4 xsi:type="xsd:double">`+amount+`</Double_4>`) {
			t.Errorf("refund %d lacks the amount %s:\n%s", i, amount, body)
		}
	}
}

func TestRefundFails(t *testing.T) {
	verified := tx
	verified.ReferenceID = "R1"

	g, server := newGateway(t, "")
	if _, err := g.Refund(context.Background(), verified); err == nil {
		t.Error("refund without a password: no error")
	}
	if len(server.Requests()) != 0 {
		t.Errorf("requests = %d, want none", len(server.Requests()))
	}

	g, server = newGateway(t, "P1")
	server.Text(referenceURL, http.StatusOK, "text/xml", envelope("reverseTransaction1", "-17"))
	_, err := g.RefundPartially(context.Background(), verified, gopay.Tomans(400))
	if e := gatewaytest.Error(t, err, saman.Name, gopay.OpRefundPartially); e.Code != "-17" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("refund without the reference: error %v, want ErrMissingData", err)
	}
}

func TestName(t *testing.T) {
	if got := new(saman.Gateway).Name(); got != saman.Name {
		t.Errorf("Name() = %q, want %q", got, saman.Name)
	}
}

var (
	_ gopay.Gateway         = (*saman.Gateway)(nil)
	_ gopay.Refunder        = (*saman.Gateway)(nil)
	_ gopay.PartialRefunder = (*saman.Gateway)(nil)
)
