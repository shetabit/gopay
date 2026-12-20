package torobpay_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/torobpay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	oauthURL  = "POST cpg.torobpay.com/api/online/v1/oauth/token"
	tokenURL  = "POST cpg.torobpay.com/api/online/payment/v1/token"
	verifyURL = "POST cpg.torobpay.com/api/online/payment/v1/verify"
	statusURL = "GET cpg.torobpay.com/api/online/payment/v1/status"
)

func newGateway(t *testing.T) (*torobpay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(oauthURL, http.StatusOK, `{"access_token":"AT1","expires_in":3600}`)
	g, err := torobpay.New(torobpay.Config{
		ClientID: "C1", ClientSecret: "S1", Username: "U1", Password: "P1",
		CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := torobpay.New(torobpay.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a client: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"successful":true,"response":{"paymentToken":"PT1","paymentPageUrl":"https://pay.torobpay.com/"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(4000), OrderID: "42", Payer: gopay.Payer{Name: "Ali", Mobile: "+989121234567"},
		Items: []gopay.Item{{ID: "B1", Name: "a book", Category: "books", Price: gopay.Tomans(4000)}},
		Options: []gopay.Option{torobpay.Customer{
			Address: "No. 1, Azadi St.", PostalCode: "1234567890", City: "Tehran", Province: "Tehran", RegistrationPhone: "09351234567",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Redirect{Method: http.MethodGet, URL: "https://pay.torobpay.com/", Fields: map[string]string{"payment_token": "PT1"}}
	if !reflect.DeepEqual(checkout.Redirect, want) || checkout.Transaction.ID != "PT1" {
		t.Errorf("checkout = %+v", checkout)
	}
	body := server.Request(1).JSON(t)
	for name, want := range map[string]any{
		"paymentMethodTypeDto": "ONLINE_CREDIT", "mobile": "09121234567", "customer_full_name": "Ali",
		"address": "No. 1, Azadi St.", "postalCode": "1234567890", "city": "Tehran", "province": "Tehran",
		"registration_phone_number": "09351234567",
	} {
		if body[name] != want {
			t.Errorf("%s = %v, want %v", name, body[name], want)
		}
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusBadRequest, `{"successful":false,"error":{"message":"the cart is not valid"}}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(4000), Items: []gopay.Item{{Name: "a book", Price: gopay.Tomans(4000)}},
	})

	if e := gatewaytest.Error(t, err, torobpay.Name, gopay.OpPurchase); e.Message != "the cart is not valid" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: torobpay.Name, ID: "PT1", OrderID: "42", Amount: gopay.Tomans(4000)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"successful":true,"response":{"transactionId":"T9"}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"state": {"OK"}})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.ReferenceID != "T9" {
		t.Errorf("receipt = %+v", receipt)
	}

	if _, err := g.Verify(context.Background(), tx, url.Values{"state": {"NOK"}}); !errors.Is(err, gopay.ErrNotPaid) {
		t.Errorf("verify of a failed payment: error %v, want ErrNotPaid", err)
	}
}

func TestInquireTellsARevertedPaymentIsRefunded(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(statusURL, http.StatusOK, `{"successful":true,"response":{"status":"REVERT"}}`)

	inquiry, err := g.Inquire(context.Background(), tx)
	if err != nil {
		t.Fatal(err)
	}

	if inquiry.Status != gopay.StatusRefunded || inquiry.Gateway != torobpay.Name {
		t.Errorf("inquiry = %+v", inquiry)
	}
}

var (
	_ gopay.Gateway            = (*torobpay.Gateway)(nil)
	_ gopay.Inquirer           = (*torobpay.Gateway)(nil)
	_ gopay.EligibilityChecker = (*torobpay.Gateway)(nil)
	_ gopay.Settler            = (*torobpay.Gateway)(nil)
	_ gopay.Canceler           = (*torobpay.Gateway)(nil)
	_ gopay.Refunder           = (*torobpay.Gateway)(nil)
	_ gopay.Updater            = (*torobpay.Gateway)(nil)
)
