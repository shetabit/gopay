package yekpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/yekpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	serverURL = "POST gate.yekpay.com/api/payment/server"
	namespace = "https://gate.yekpay.com/api/payment/server/app/http/controllers/api/paymentcontroller"
)

func answer(operation, result string) string {
	return `<?xml version="1.0" encoding="UTF-8"?><SOAP-ENV:Envelope xmlns:SOAP-ENV="http://schemas.xmlsoap.org/soap/envelope/" xmlns:ns1="` + namespace + `">` +
		`<SOAP-ENV:Body><ns1:` + operation + `Response><result>` + result + `</result></ns1:` + operation + `Response></SOAP-ENV:Body></SOAP-ENV:Envelope>`
}

func newGateway(t *testing.T) (*yekpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := yekpay.New(yekpay.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchant(t *testing.T) {
	if _, err := yekpay.New(yekpay.Config{}); err == nil {
		t.Error("New without a merchant: no error")
	}
	if _, err := yekpay.New(yekpay.Config{MerchantID: "M1", Currency: "XYZ"}); err == nil {
		t.Error("New with a currency Yekpay does not take: no error")
	}
}

var euros = gopay.Money{Value: 1050, Currency: "EUR"}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serverURL, http.StatusOK, "text/xml; charset=utf-8", answer("request", `{"Code":100,"Description":"Success","Authority":"auth-1"}`))

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: euros, OrderID: "42", Description: "a book",
		Payer:   gopay.Payer{Name: "Ali Reza Rezaei", Email: "ali@example.test", Mobile: "+989121234567"},
		Options: []gopay.Option{yekpay.Customer{Address: "Street 1", Country: "Germany", PostalCode: "10115", City: "Berlin"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: yekpay.Name, ID: "auth-1", OrderID: "42", Amount: euros}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://gate.yekpay.com/api/payment/start/auth-1" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	if got := request.Header.Get("SOAPAction"); got != `"`+namespace+`/#request"` {
		t.Errorf("SOAPAction = %s", got)
	}
	wantBody := `<ns:request xmlns:ns="` + namespace + `"><parameters><merchantId>M1</merchantId><amount>10.50</amount>` +
		`<callback>https://shop.test/back</callback><orderNumber>42</orderNumber><fromCurrencyCode>978</fromCurrencyCode>` +
		`<toCurrencyCode>364</toCurrencyCode><firstName>Ali</firstName><lastName>Reza Rezaei</lastName><email>ali@example.test</email>` +
		`<mobile>+989121234567</mobile><address>Street 1</address><country>Germany</country><postalCode>10115</postalCode>` +
		`<city>Berlin</city><description>a book</description></parameters></ns:request>`
	if body := string(request.Body); !strings.Contains(body, wantBody) {
		t.Errorf("the request lacks %s:\n%s", wantBody, body)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serverURL, http.StatusOK, "text/xml", answer("request", `{"Code":-5,"Description":"the amount is not valid"}`))

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: euros})

	if e := gatewaytest.Error(t, err, yekpay.Name, gopay.OpPurchase); e.Code != "-5" || e.Message != "the amount is not valid" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Money{Value: 1, Currency: "BTC"}}); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("purchase in bitcoins: error %v, want ErrInvalidAmount", err)
	}
}

var tx = gopay.Transaction{Gateway: yekpay.Name, ID: "auth-1", OrderID: "42", Amount: euros}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serverURL, http.StatusOK, "text/xml", answer("verify", `{"Code":100,"Description":"Success","Reference":"ref-1","OrderNo":"42"}`))

	receipt, err := g.Verify(context.Background(), tx, url.Values{"authority": {"auth-1"}, "success": {"1"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "ref-1" || receipt.Details["OrderNo"] != "42" {
		t.Errorf("receipt = %+v", receipt)
	}
	request := server.Request(0)
	wantBody := `<ns:verify xmlns:ns="` + namespace + `"><parameters><merchantId>M1</merchantId><authority>auth-1</authority></parameters></ns:verify>`
	if body := string(request.Body); !strings.Contains(body, wantBody) || request.Header.Get("SOAPAction") != `"`+namespace+`/#verify"` {
		t.Errorf("the request lacks %s:\n%s", wantBody, body)
	}
}

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.Text(serverURL, http.StatusOK, "text/xml", answer("verify", `{"Code":-4,"Description":"the authority is not valid"}`))

	_, err := g.Verify(context.Background(), tx, url.Values{"authority": {"auth-1"}})

	if e := gatewaytest.Error(t, err, yekpay.Name, gopay.OpVerify); e.Code != "-4" {
		t.Errorf("error = %#v", e)
	}
	if _, err := g.Verify(context.Background(), tx, url.Values{"authority": {"auth-2"}}); !errors.Is(err, gopay.ErrMismatch) {
		t.Errorf("verify of another: error %v, want ErrMismatch", err)
	}
}

func TestOptionsAreOfTheGateway(t *testing.T) {
	if got := (yekpay.Customer{}).Gateway(); got != yekpay.Name {
		t.Errorf("Customer is of %s", got)
	}
}

func TestName(t *testing.T) {
	if got := new(yekpay.Gateway).Name(); got != yekpay.Name {
		t.Errorf("Name() = %q, want %q", got, yekpay.Name)
	}
}

var _ gopay.Gateway = (*yekpay.Gateway)(nil)
