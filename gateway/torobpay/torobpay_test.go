package torobpay_test

import (
	"context"
	"encoding/base64"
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

func TestPurchaseSendsTheCart(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"successful":true,"response":{"paymentToken":"PT1","paymentPageUrl":"https://pay.torobpay.com/"}}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(9000), OrderID: "42", Payer: gopay.Payer{Mobile: "09121234567"},
		Items: []gopay.Item{
			{ID: "B1", Name: "a book", Category: "books", Quantity: 2, Price: gopay.Tomans(4000)},
			{Name: "a pen", Category: "stationery", Price: gopay.Tomans(2000)},
		},
		Options: []gopay.Option{torobpay.Cart{
			Shipping: gopay.Tomans(500), Tax: gopay.Tomans(500), Discount: gopay.Tomans(1000),
			Commissions: map[string]int{"B1": 101},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	oauth := server.Request(0)
	wantForm := url.Values{"grant_type": {"password"}, "scope": {"online-merchant"}, "username": {"U1"}, "password": {"P1"}}
	if form := oauth.Form(t); !reflect.DeepEqual(form, wantForm) || oauth.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("C1:S1")) {
		t.Errorf("oauth = %v with %q", form, oauth.Header.Get("Authorization"))
	}
	request := server.Request(1)
	wantBody := map[string]any{
		"amount": float64(90000), "mobile": "09121234567", "transactionId": "42", "returnURL": "https://shop.test/back",
		"paymentMethodTypeDto": "ONLINE_CREDIT", "discountAmount": float64(10000),
		"cartList": []any{map[string]any{
			"cartId": "42", "totalAmount": float64(100000), "shippingAmount": float64(5000), "taxAmount": float64(5000),
			"isShipmentIncluded": false, "isTaxIncluded": false,
			"cartItems": []any{
				map[string]any{"id": "B1", "name": "a book", "category": "books", "count": float64(2), "amount": float64(40000), "commissionType": float64(101)},
				map[string]any{"id": "2", "name": "a pen", "category": "stationery", "count": float64(1), "amount": float64(20000)},
			},
		}},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer AT1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseNeedsItems(t *testing.T) {
	g, server := newGateway(t)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(4000)})

	if !errors.Is(err, gopay.ErrMissingData) || len(server.Requests()) != 0 {
		t.Errorf("error = %v, want ErrMissingData without a request", err)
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

func TestTheTokenIsKeptAndRenewed(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(statusURL,
		gatewaytest.Answer{Status: http.StatusOK, Body: `{"successful":true,"response":{"status":"PENDING"}}`},
		gatewaytest.Answer{Status: http.StatusUnauthorized, Body: `{}`},
		gatewaytest.Answer{Status: http.StatusOK, Body: `{"successful":true,"response":{"status":"VERIFY"}}`},
	)

	for range 2 {
		if _, err := g.Inquire(context.Background(), tx); err != nil {
			t.Fatal(err)
		}
	}

	var logins int
	for _, r := range server.Requests() {
		if r.Path == "/api/online/v1/oauth/token" {
			logins++
		}
	}
	if logins != 2 {
		t.Errorf("logins = %d, want one, and one more after the 401", logins)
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

func TestVerifyFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"successful":false,"errorData":{"errorCode":1010,"message":"not verified"}}`)

	_, err := g.Verify(context.Background(), tx, nil)

	if e := gatewaytest.Error(t, err, torobpay.Name, gopay.OpVerify); e.Code != "1010" || e.Message != "not verified" {
		t.Errorf("error = %#v", e)
	}
}

func TestVerifyAsksTheStatusWhenTheGatewayDoesNotAnswer(t *testing.T) {
	for status, want := range map[string]error{"VERIFY": nil, "PENDING": gopay.ErrPending} {
		g, server := newGateway(t)
		server.Handle(verifyURL, func(w http.ResponseWriter, r *http.Request) {
			panic(http.ErrAbortHandler) // drops the connection
		})
		server.JSON(statusURL, http.StatusOK, `{"successful":true,"response":{"status":"`+status+`","transactionId":"T9"}}`)

		receipt, err := g.Verify(context.Background(), tx, nil)

		if !errors.Is(err, want) || want == nil && (receipt == nil || receipt.ReferenceID != "T9") {
			t.Errorf("verify of a payment of the status %s = %+v, %v; want %v", status, receipt, err, want)
		}
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"PENDING": gopay.StatusPending, "VERIFY": gopay.StatusVerified, "SETTLE": gopay.StatusSettled,
		"REVERT": gopay.StatusRefunded, "CANCEL": gopay.StatusCanceled, "OTHER": gopay.StatusUnknown,
	} {
		g, server := newGateway(t)
		server.JSON(statusURL, http.StatusOK, `{"successful":true,"response":{"status":"`+status+`"}}`)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want || inquiry.Gateway != torobpay.Name || server.Request(1).Query().Get("paymentToken") != "PT1" {
			t.Errorf("inquiry of %s = %+v, want %s", status, inquiry, want)
		}
	}
}

func TestCheckEligibility(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("GET cpg.torobpay.com/api/online/offer/v1/eligible", http.StatusOK,
		`{"successful":true,"response":{"eligible":true,"title_message":"pay later","description":"no interest"}}`)

	eligibility, err := g.CheckEligibility(context.Background(), gopay.Invoice{Amount: gopay.Tomans(4000)})
	if err != nil {
		t.Fatal(err)
	}

	if !eligibility.Eligible || eligibility.Gateway != torobpay.Name || eligibility.Title != "pay later" {
		t.Errorf("eligibility = %+v", eligibility)
	}
	if got := server.Request(1).Query().Get("amount"); got != "40000" {
		t.Errorf("amount = %s, want the rials", got)
	}
}

func TestFollowUps(t *testing.T) {
	type call func(*torobpay.Gateway) (*gopay.Receipt, error)
	tests := map[string]call{
		"settle": func(g *torobpay.Gateway) (*gopay.Receipt, error) { return g.Settle(context.Background(), tx) },
		"cancel": func(g *torobpay.Gateway) (*gopay.Receipt, error) { return g.Cancel(context.Background(), tx) },
		"revert": func(g *torobpay.Gateway) (*gopay.Receipt, error) { return g.Refund(context.Background(), tx) },
	}
	for path, f := range tests {
		t.Run(path, func(t *testing.T) {
			g, server := newGateway(t)
			server.JSON("POST cpg.torobpay.com/api/online/payment/v1/"+path, http.StatusOK,
				`{"successful":true,"response":{"transactionId":"T9"}}`)

			receipt, err := f(g)
			if err != nil {
				t.Fatal(err)
			}

			if receipt.ReferenceID != "T9" || receipt.Gateway != torobpay.Name {
				t.Errorf("receipt = %+v", receipt)
			}
			if body := server.Request(1).JSON(t); !reflect.DeepEqual(body, map[string]any{"paymentToken": "PT1"}) {
				t.Errorf("request = %v", body)
			}
		})
	}
}

func TestUpdateSendsTheNameOfThePayer(t *testing.T) {
	g, server := newGateway(t)
	server.JSON("POST cpg.torobpay.com/api/online/payment/v1/update", http.StatusOK, `{"successful":true,"response":{"transactionId":"T9"}}`)

	receipt, err := g.Update(context.Background(), tx, gopay.Invoice{
		Amount: gopay.Tomans(3000), Payer: gopay.Payer{Name: "Ali"},
		Items: []gopay.Item{{Name: "a book", Price: gopay.Tomans(3000)}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.Amount != gopay.Tomans(3000) {
		t.Errorf("receipt = %+v, want the new amount", receipt)
	}
	body := server.Request(1).JSON(t)
	if body["paymentToken"] != "PT1" || body["amount"] != float64(30000) || body["customer_full_name"] != "Ali" {
		t.Errorf("request = %v", body)
	}
}

func TestName(t *testing.T) {
	if got := new(torobpay.Gateway).Name(); got != torobpay.Name {
		t.Errorf("Name() = %q, want %q", got, torobpay.Name)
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
