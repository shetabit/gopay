package zarinpal_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/zarinpal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST api.zarinpal.com/pg/v4/payment/request.json"
	verifyURL  = "POST api.zarinpal.com/pg/v4/payment/verify.json"
	inquiryURL = "POST payment.zarinpal.com/pg/v4/payment/inquiry.json"
	reverseURL = "POST payment.zarinpal.com/pg/v4/payment/reverse.json"
	soapURL    = "POST payment.zarinpal.com/pg/v4/soap/services/WebGate/service"
)

func newGateway(t *testing.T, cfg zarinpal.Config) (*zarinpal.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	if cfg.MerchantID == "" {
		cfg.MerchantID = "zarinpal-merchant"
	}
	if cfg.CallbackURL == "" {
		cfg.CallbackURL = "https://shop.test/back"
	}
	cfg.HTTPClient = server.Client()
	g, err := zarinpal.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func gatewayError(t *testing.T, err error, op gopay.Op) *gopay.Error {
	t.Helper()
	return gatewaytest.Error(t, err, zarinpal.Name, op)
}

func TestNew(t *testing.T) {
	if _, err := zarinpal.New(zarinpal.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
	if _, err := zarinpal.New(zarinpal.Config{MerchantID: "m", Mode: zarinpal.Mode(9)}); err == nil {
		t.Error("New with an unknown mode: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(requestURL, http.StatusOK, `{"data":{"code":100,"message":"Success","authority":"A1"},"errors":[]}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount:  gopay.Tomans(1000),
		OrderID: "42",
		Payer:   gopay.Payer{Mobile: "09121234567", Email: "payer@example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: zarinpal.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://www.zarinpal.com/pg/StartPay/A1" || r.Fields != nil {
		t.Errorf("redirect = %+v", r)
	}
	body := server.Request(0).JSON(t)
	wantBody := map[string]any{
		"merchant_id":  "zarinpal-merchant",
		"amount":       float64(10000),
		"currency":     "IRR",
		"callback_url": "https://shop.test/back",
		"description":  "payment using zarinpal",
		"metadata":     map[string]any{"mobile": "09121234567", "email": "payer@example.com", "order_id": "42"},
	}
	if !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchaseSendsTheWagesAndTheDescription(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Description: "a payment of the shop"})
	server.JSON(requestURL, http.StatusOK, `{"data":{"code":100,"authority":"A1"},"errors":[]}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount:  gopay.Rials(50000),
		Options: []gopay.Option{zarinpal.Wages{{IBAN: "IR130570028780010957775103", Amount: gopay.Tomans(1000), Description: "share"}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	body := server.Request(0).JSON(t)
	wantWages := []any{map[string]any{
		"iban": "IR130570028780010957775103", "amount": float64(10000), "description": "share",
	}}
	if !reflect.DeepEqual(body["wages"], wantWages) || body["description"] != "a payment of the shop" {
		t.Errorf("wages = %v, description = %v", body["wages"], body["description"])
	}
	if _, ok := body["metadata"].(map[string]any)["mobile"]; ok {
		t.Error("the metadata has a mobile the invoice does not have")
	}
}

func TestPurchaseFailures(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantCode string
	}{
		{"gateway error", http.StatusUnprocessableEntity, `{"data":[],"errors":{"code":-9,"message":"The input params invalid","validations":[]}}`, "-9"},
		{"error in the data", http.StatusOK, `{"data":{"code":-12},"errors":[]}`, "-12"},
		{"error in a list", http.StatusOK, `{"data":[],"errors":[{"code":-11}]}`, "-11"},
		{"no authority", http.StatusOK, `{"data":{"code":100},"errors":[]}`, ""},
		{"empty data", http.StatusOK, `{"data":[],"errors":[]}`, ""},
		{"not json", http.StatusServiceUnavailable, `<html>Service unavailable</html>`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, zarinpal.Config{})
			server.JSON(requestURL, tt.status, tt.body)

			_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})

			gatewayErr := gatewayError(t, err, gopay.OpPurchase)
			if gatewayErr.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", gatewayErr.Code, tt.wantCode)
			}
			if tt.wantCode == "-9" && gatewayErr.Message != "خطای اعتبار سنجی - مقادیر ورودی ها را کنترل کنید!" {
				t.Errorf("message = %q, want the translation of the code", gatewayErr.Message)
			}
		})
	}
}

func TestPurchaseRefusesInvoicesItCannotTake(t *testing.T) {
	tests := []struct {
		name string
		inv  gopay.Invoice
		want error
	}{
		{"dollars", gopay.Invoice{Amount: gopay.Money{Value: 100, Currency: gopay.USD}}, gopay.ErrInvalidAmount},
		{"no amount", gopay.Invoice{}, gopay.ErrInvalidAmount},
		{"options of others", gopay.Invoice{Amount: gopay.Rials(1000), Options: []gopay.Option{otherOption{}}}, gopay.ErrUnsupportedOption},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, zarinpal.Config{})

			_, err := g.Purchase(context.Background(), tt.inv)

			if !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if len(server.Requests()) != 0 {
				t.Error("the gateway was called")
			}
		})
	}
}

type otherOption struct{}

func (otherOption) Gateway() string { return "sep" }

func TestPurchaseInSandboxMode(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Mode: zarinpal.Sandbox})
	server.JSON("POST sandbox.zarinpal.com/pg/v4/payment/request.json", http.StatusOK,
		`{"data":{"code":100,"authority":"A1"},"errors":[]}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})
	if err != nil {
		t.Fatal(err)
	}

	if checkout.Redirect.URL != "https://sandbox.zarinpal.com/pg/StartPay/A1" {
		t.Errorf("redirect = %s", checkout.Redirect.URL)
	}
}

var tx = gopay.Transaction{Gateway: zarinpal.Name, ID: "A1", OrderID: "42", Amount: gopay.Tomans(1000)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(verifyURL, http.StatusOK, `{"data":{"code":100,"message":"Verified","card_hash":"H",
		"card_pan":"502229******5995","ref_id":201,"fee_type":"Merchant","fee":0},"errors":[]}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"Authority": {"A1"}, "Status": {"OK"}})
	if err != nil {
		t.Fatal(err)
	}

	want := tx
	want.ReferenceID = "201"
	if receipt.Transaction != want || receipt.Card != "502229******5995" {
		t.Errorf("receipt = %+v", receipt)
	}
	if receipt.Details["card_hash"] != "H" || receipt.Details["fee_type"] != "Merchant" || receipt.Details["code"] != "100" {
		t.Errorf("details = %v", receipt.Details)
	}
	body := server.Request(0).JSON(t)
	wantBody := map[string]any{"merchant_id": "zarinpal-merchant", "authority": "A1", "amount": float64(10000)}
	if !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
}

func TestVerifyOfAPaymentVerifiedBefore(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(verifyURL, http.StatusOK, `{"data":{"code":101,"message":"Verified","ref_id":201},"errors":[]}`)

	receipt, err := g.Verify(context.Background(), tx, nil)

	if !errors.Is(err, gopay.ErrAlreadyVerified) {
		t.Fatalf("error = %v, want ErrAlreadyVerified", err)
	}
	if receipt == nil || receipt.ReferenceID != "201" {
		t.Errorf("receipt = %+v, want the one of the payment", receipt)
	}
}

func TestVerifyFailures(t *testing.T) {
	tests := []struct {
		name     string
		params   url.Values
		body     string
		want     error
		wantCode string
	}{
		{"not paid", nil, `{"data":[],"errors":{"code":-51,"message":"Session is not valid"}}`, gopay.ErrNotPaid, "-51"},
		{"another amount", nil, `{"data":[],"errors":{"code":-50}}`, gopay.ErrMismatch, "-50"},
		{"invalid authority", nil, `{"data":[],"errors":{"code":-54}}`, nil, "-54"},
		{"no reference", nil, `{"data":{"code":100},"errors":[]}`, nil, ""},
		{"canceled", url.Values{"Authority": {"A1"}, "Status": {"NOK"}}, "", gopay.ErrNotPaid, ""},
		{"another authority", url.Values{"Authority": {"A2"}, "Status": {"OK"}}, "", gopay.ErrMismatch, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g, server := newGateway(t, zarinpal.Config{})
			if tt.body != "" {
				server.JSON(verifyURL, http.StatusOK, tt.body)
			}

			receipt, err := g.Verify(context.Background(), tx, tt.params)

			gatewayErr := gatewayError(t, err, gopay.OpVerify)
			if receipt != nil {
				t.Errorf("receipt = %+v, want none", receipt)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if gatewayErr.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", gatewayErr.Code, tt.wantCode)
			}
			if tt.body == "" && len(server.Requests()) != 0 {
				t.Error("the gateway was called")
			}
		})
	}
}

func TestVerifyNeedsTheTransactionID(t *testing.T) {
	g, _ := newGateway(t, zarinpal.Config{})

	_, err := g.Verify(context.Background(), gopay.Transaction{Amount: gopay.Rials(1000)}, nil)

	if !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("error = %v, want ErrMissingData", err)
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"VERIFIED": gopay.StatusSettled,
		"PAID":     gopay.StatusPaid,
		"IN_BANK":  gopay.StatusPending,
		"FAILED":   gopay.StatusFailed,
		"REVERSED": gopay.StatusRefunded,
		"OTHER":    gopay.StatusUnknown,
	} {
		t.Run(status, func(t *testing.T) {
			g, server := newGateway(t, zarinpal.Config{})
			server.JSON(inquiryURL, http.StatusOK, `{"data":{"code":100,"message":"Success","status":"`+status+`"},"errors":[]}`)

			inquiry, err := g.Inquire(context.Background(), tx)
			if err != nil {
				t.Fatal(err)
			}

			if inquiry.Gateway != zarinpal.Name || inquiry.Status != want || inquiry.Details["status"] != status {
				t.Errorf("inquiry = %+v, want the status %s", inquiry, want)
			}
			body := server.Request(0).JSON(t)
			if body["merchant_id"] != "zarinpal-merchant" || body["authority"] != "A1" {
				t.Errorf("request = %v", body)
			}
		})
	}
}

func TestInquireFails(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(inquiryURL, http.StatusOK, `{"data":[],"errors":{"code":-54}}`)

	_, err := g.Inquire(context.Background(), tx)

	if gatewayError(t, err, gopay.OpInquire).Code != "-54" {
		t.Errorf("error = %v, want the code of the gateway", err)
	}
}

func TestRefund(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(reverseURL, http.StatusOK, `{"data":{"code":100,"message":"Reversed"},"errors":[]}`)
	paid := tx
	paid.ReferenceID = "201"

	receipt, err := g.Refund(context.Background(), paid)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Transaction != paid || receipt.Details["message"] != "Reversed" {
		t.Errorf("receipt = %+v", receipt)
	}
	body := server.Request(0).JSON(t)
	if body["merchant_id"] != "zarinpal-merchant" || body["authority"] != "A1" {
		t.Errorf("request = %v", body)
	}
}

func TestRefundFails(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{})
	server.JSON(reverseURL, http.StatusOK, `{"data":[],"errors":{"code":-63}}`)

	_, err := g.Refund(context.Background(), tx)

	gatewayErr := gatewayError(t, err, gopay.OpRefund)
	if gatewayErr.Code != "-63" || !strings.Contains(gatewayErr.Message, "30 دقیقه") {
		t.Errorf("error = %v, want the translated code of the gateway", err)
	}
}

func TestSandboxInquiriesAndRefunds(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Mode: zarinpal.Sandbox})
	server.JSON("POST sandbox.zarinpal.com/pg/v4/payment/inquiry.json", http.StatusOK, `{"data":{"code":100,"status":"PAID"},"errors":[]}`)
	server.JSON("POST sandbox.zarinpal.com/pg/v4/payment/reverse.json", http.StatusOK, `{"data":{"code":100},"errors":[]}`)

	if _, err := g.Inquire(context.Background(), tx); err != nil {
		t.Error(err)
	}
	if _, err := g.Refund(context.Background(), tx); err != nil {
		t.Error(err)
	}
}

func TestZarinGate(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Mode: zarinpal.ZarinGate})
	server.Text(soapURL, http.StatusOK, "text/xml", `<?xml version="1.0" encoding="UTF-8"?>
<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ns1="http://zarinpal.com/">
<SOAP-ENV:Body><ns1:PaymentRequestResponse><ns1:Status>100</ns1:Status><ns1:Authority>A1</ns1:Authority>
</ns1:PaymentRequestResponse></SOAP-ENV:Body></SOAP-ENV:Envelope>`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), Payer: gopay.Payer{Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	if checkout.Transaction.ID != "A1" || checkout.Redirect.URL != "https://www.zarinpal.com/pg/StartPay/A1/ZarinGate" {
		t.Errorf("checkout = %+v", checkout)
	}
	request := server.Request(0)
	if got := request.Header.Get("SOAPAction"); got != `"#PaymentRequest"` {
		t.Errorf("SOAPAction = %s", got)
	}
	want := `<PaymentRequest xmlns="http://zarinpal.com/"><MerchantID>zarinpal-merchant</MerchantID>` +
		`<Amount>1000</Amount><Description>payment using zarinpal</Description><Email></Email>` +
		`<Mobile>09121234567</Mobile><CallbackURL>https://shop.test/back</CallbackURL></PaymentRequest>`
	if !strings.Contains(string(request.Body), want) {
		t.Errorf("the request lacks %s:\n%s", want, request.Body)
	}
}

func TestZarinGateVerify(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Mode: zarinpal.ZarinGate})
	server.Text(soapURL, http.StatusOK, "text/xml", `<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/">
<SOAP-ENV:Body><ns1:PaymentVerificationResponse xmlns:ns1="http://zarinpal.com/"><ns1:Status>100</ns1:Status>
<ns1:RefID>201</ns1:RefID></ns1:PaymentVerificationResponse></SOAP-ENV:Body></SOAP-ENV:Envelope>`)

	receipt, err := g.Verify(context.Background(), tx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "201" {
		t.Errorf("receipt = %+v", receipt)
	}
	request := server.Request(0)
	want := `<PaymentVerification xmlns="http://zarinpal.com/"><MerchantID>zarinpal-merchant</MerchantID>` +
		`<Authority>A1</Authority><Amount>1000</Amount></PaymentVerification>`
	if request.Header.Get("SOAPAction") != `"#PaymentVerification"` || !strings.Contains(string(request.Body), want) {
		t.Errorf("the request lacks %s:\n%s", want, request.Body)
	}
}

func TestZarinGateFailures(t *testing.T) {
	g, server := newGateway(t, zarinpal.Config{Mode: zarinpal.ZarinGate})
	server.Text(soapURL, http.StatusOK, "text/xml", `<SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/">
<SOAP-ENV:Body><ns1:Response xmlns:ns1="http://zarinpal.com/"><ns1:Status>-11</ns1:Status><ns1:Authority></ns1:Authority>
<ns1:RefID>0</ns1:RefID></ns1:Response></SOAP-ENV:Body></SOAP-ENV:Envelope>`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})
	if gatewayError(t, err, gopay.OpPurchase).Code != "-11" {
		t.Errorf("purchase error = %v, want the code of the gateway", err)
	}
	_, err = g.Verify(context.Background(), tx, nil)
	if gatewayError(t, err, gopay.OpVerify).Code != "-11" {
		t.Errorf("verify error = %v, want the code of the gateway", err)
	}
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(15)}); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("purchase of 15 rials: error %v, want ErrInvalidAmount", err)
	}
}

func TestName(t *testing.T) {
	if got := new(zarinpal.Gateway).Name(); got != zarinpal.Name {
		t.Errorf("Name() = %q, want %q", got, zarinpal.Name)
	}
}

// The gateway has every feature zarinpal has.
var (
	_ gopay.Gateway  = (*zarinpal.Gateway)(nil)
	_ gopay.Inquirer = (*zarinpal.Gateway)(nil)
	_ gopay.Refunder = (*zarinpal.Gateway)(nil)
)
