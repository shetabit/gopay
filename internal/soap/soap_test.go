package soap_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/shetabit/gopay/internal/gatewaytest"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/soap"
)

func TestCallSendsAnEnvelopeWithUnqualifiedParams(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Text("POST /pgw", http.StatusOK, "text/xml; charset=utf-8", `<?xml version="1.0"?>
<S:Envelope xmlns:S="http://schemas.xmlsoap.org/soap/envelope/"><S:Body>
<ns2:bpPayRequestResponse xmlns:ns2="http://interfaces.core.sw.bps.com/"><return>0,AF82041a2Bf6989c7fF9</return></ns2:bpPayRequestResponse>
</S:Body></S:Envelope>`)

	answer, err := soap.Call(context.Background(), httpx.Client{}, server.URL+"/pgw", "", soap.Request{
		Namespace: "http://interfaces.core.sw.bps.com/",
		Operation: "bpPayRequest",
		Params: []soap.Param{
			{Name: "terminalId", Value: "1"},
			{Name: "additionalData", Value: `<a & "b">`},
		},
	})

	if err != nil {
		t.Fatal(err)
	}
	if got := answer.Get("return"); got != "0,AF82041a2Bf6989c7fF9" {
		t.Errorf(`Get("return") = %q`, got)
	}
	request := server.Request(0)
	if got := request.Header.Get("Content-Type"); got != "text/xml; charset=utf-8" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := request.Header.Get("SOAPAction"); got != `""` {
		t.Errorf("SOAPAction = %q, want an empty quoted action", got)
	}
	body := string(request.Body)
	for _, want := range []string{
		`<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"`,
		`<soap:Body><ns:bpPayRequest xmlns:ns="http://interfaces.core.sw.bps.com/">` +
			`<terminalId>1</terminalId><additionalData>&lt;a &amp; &#34;b&#34;&gt;</additionalData>` +
			`</ns:bpPayRequest></soap:Body>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the envelope lacks %s:\n%s", want, body)
		}
	}
}

func TestCallSendsQualifiedNestedAndTypedParams(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Text("POST /sale", http.StatusOK, "text/xml", `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/">
<soap:Body><SalePaymentRequestResponse xmlns="https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService">
<SalePaymentRequestResult><Token>1234</Token><Message /><Status>0</Status></SalePaymentRequestResult>
</SalePaymentRequestResponse></soap:Body></soap:Envelope>`)

	answer, err := soap.Call(context.Background(), httpx.Client{}, server.URL+"/sale",
		"https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService/SalePaymentRequest", soap.Request{
			Namespace: "https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService",
			Operation: "SalePaymentRequest",
			Qualified: true,
			Params: []soap.Param{{Name: "requestData", Params: []soap.Param{
				{Name: "LoginAccount", Value: "PIN"},
				{Name: "Amount", Value: "1000", Type: "xsd:long"},
			}}},
		})

	if err != nil {
		t.Fatal(err)
	}
	if answer.Get("Token") != "1234" || answer.Get("Status") != "0" || !answer.Has("Message") || answer.Has("Nope") {
		t.Errorf("answer: Token %q, Status %q", answer.Get("Token"), answer.Get("Status"))
	}
	request := server.Request(0)
	if got := request.Header.Get("SOAPAction"); got != `"https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService/SalePaymentRequest"` {
		t.Errorf("SOAPAction = %q", got)
	}
	want := `<SalePaymentRequest xmlns="https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService">` +
		`<requestData><LoginAccount>PIN</LoginAccount><Amount xsi:type="xsd:long">1000</Amount></requestData>` +
		`</SalePaymentRequest>`
	if !strings.Contains(string(request.Body), want) {
		t.Errorf("the envelope lacks %s:\n%s", want, request.Body)
	}
}

func TestCallSendsAnEncodedRequest(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Text("POST /ref", http.StatusOK, "text/xml", `<soapenv:Envelope xmlns:soapenv="http://schemas.xmlsoap.org/soap/envelope/">
<soapenv:Body><ns1:verifyTransactionResponse xmlns:ns1="urn:Foo"><result xsi:type="xsd:double">10000.0</result>
</ns1:verifyTransactionResponse></soapenv:Body></soapenv:Envelope>`)

	answer, err := soap.Call(context.Background(), httpx.Client{}, server.URL+"/ref", "", soap.Request{
		Namespace: "urn:Foo",
		Operation: "verifyTransaction",
		Encoded:   true,
		Params:    []soap.Param{{Name: "String_1", Value: "R1", Type: "xsd:string"}},
	})

	if err != nil {
		t.Fatal(err)
	}
	if got := answer.Get("result"); got != "10000.0" {
		t.Errorf(`Get("result") = %q`, got)
	}
	want := `<ns:verifyTransaction xmlns:ns="urn:Foo" soap:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/">` +
		`<String_1 xsi:type="xsd:string">R1</String_1></ns:verifyTransaction>`
	if body := string(server.Request(0).Body); !strings.Contains(body, want) {
		t.Errorf("the envelope lacks %s:\n%s", want, body)
	}
}

func TestCallReturnsTheFaultOfTheService(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Text("POST /pgw", http.StatusInternalServerError, "text/xml", `<soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/">
<soap:Body><soap:Fault><faultcode>soap:Server</faultcode><faultstring>Invalid terminal</faultstring></soap:Fault></soap:Body>
</soap:Envelope>`)

	_, err := soap.Call(context.Background(), httpx.Client{}, server.URL+"/pgw", "", soap.Request{Operation: "x"})

	var fault *soap.Fault
	if !errors.As(err, &fault) || fault.Code != "soap:Server" || fault.String != "Invalid terminal" {
		t.Fatalf("error = %v, want the fault", err)
	}
	if got := fault.Error(); got != "SOAP fault soap:Server: Invalid terminal" {
		t.Errorf("Error() = %q", got)
	}
}

func TestCallFailsOnAnswersThatAreNotSOAP(t *testing.T) {
	server := gatewaytest.NewServer(t)
	server.Text("POST /pgw", http.StatusBadGateway, "text/html", "<html><body>Bad gateway</body>")

	_, err := soap.Call(context.Background(), httpx.Client{}, server.URL+"/pgw", "", soap.Request{Operation: "x"})

	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Errorf("error = %v, want one about the answer", err)
	}
}
