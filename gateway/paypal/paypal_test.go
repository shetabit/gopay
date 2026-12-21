package paypal_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/paypal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL   = "POST api-m.paypal.com/v1/oauth2/token"
	ordersURL  = "POST api-m.paypal.com/v2/checkout/orders"
	orderURL   = "GET api-m.paypal.com/v2/checkout/orders/order-1"
	captureURL = "POST api-m.paypal.com/v2/checkout/orders/order-1/capture"
	refundURL  = "POST api-m.paypal.com/v2/payments/captures/capture-1/refund"
)

func newGateway(t *testing.T) (*paypal.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(tokenURL, http.StatusOK, `{"access_token":"AT1","token_type":"Bearer","expires_in":32400}`)
	g, err := paypal.New(paypal.Config{ClientID: "C1", ClientSecret: "S1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := paypal.New(paypal.Config{ClientID: "C1"}); err == nil {
		t.Error("New without a secret: no error")
	}
}

var dollars = gopay.Money{Value: 1050, Currency: "USD"}

const created = `{"id":"order-1","status":"CREATED","links":[{"href":"https://api-m.paypal.com/v2/checkout/orders/order-1","rel":"self","method":"GET"},` +
	`{"href":"https://www.paypal.com/checkoutnow?token=order-1","rel":"approve","method":"GET"}]}`

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(ordersURL, http.StatusCreated, created)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars, OrderID: "42", Description: "a book"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: paypal.Name, ID: "order-1", OrderID: "42", Amount: dollars}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://www.paypal.com/checkoutnow?token=order-1" {
		t.Errorf("redirect = %+v", r)
	}
	token := server.Request(0)
	if form := token.Form(t); !reflect.DeepEqual(form, url.Values{"grant_type": {"client_credentials"}}) ||
		token.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("C1:S1")) {
		t.Errorf("token request = %v with %q", form, token.Header.Get("Authorization"))
	}
	order := server.Request(1)
	wantBody := map[string]any{
		"intent": "CAPTURE",
		"purchase_units": []any{map[string]any{
			"custom_id": "42", "description": "a book", "amount": map[string]any{"currency_code": "USD", "value": "10.50"},
		}},
		"application_context": map[string]any{
			"return_url": "https://shop.test/back", "cancel_url": "https://shop.test/back", "shipping_preference": "NO_SHIPPING",
		},
	}
	if body := order.JSON(t); !reflect.DeepEqual(body, wantBody) || order.Header.Get("Authorization") != "Bearer AT1" {
		t.Errorf("order = %v with %q\nwant %v", body, order.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseKeepsTheToken(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(ordersURL, http.StatusCreated, created)

	for range 2 {
		if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars}); err != nil {
			t.Fatal(err)
		}
	}

	if n := len(server.Requests()); n != 3 {
		t.Errorf("%d requests, want one for the token and two orders", n)
	}
}

func TestPurchaseFormatsTheAmountAsPayPalTakesIt(t *testing.T) {
	for amount, want := range map[gopay.Money]string{
		{Value: 150000, Currency: "HUF"}: "1500",
		{Value: 1050, Currency: "JPY"}:   "1050",
		{Value: 1050, Currency: "EUR"}:   "10.50",
	} {
		g, server := newGateway(t)
		server.JSON(ordersURL, http.StatusCreated, created)

		if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: amount}); err != nil {
			t.Fatal(err)
		}

		units := server.Request(1).JSON(t)["purchase_units"].([]any)
		if got := units[0].(map[string]any)["amount"].(map[string]any)["value"]; got != want {
			t.Errorf("the value of %v = %v, want %s", amount, got, want)
		}
	}
	g, _ := newGateway(t)
	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Money{Value: 150050, Currency: "HUF"}}); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("forints with fillér: error %v, want ErrInvalidAmount", err)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string][2]string{
		`{"name":"UNPROCESSABLE_ENTITY","message":"The requested action could not be performed.",` +
			`"details":[{"issue":"CURRENCY_NOT_SUPPORTED","description":"Currency code is not supported."}]}`: {"CURRENCY_NOT_SUPPORTED", "Currency code is not supported."},
		`{"name":"INVALID_REQUEST","message":"the request is not valid"}`: {"INVALID_REQUEST", "the request is not valid"},
	} {
		g, server := newGateway(t)
		server.JSON(ordersURL, http.StatusUnprocessableEntity, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars})

		if e := gatewaytest.Error(t, err, paypal.Name, gopay.OpPurchase); e.Code != want[0] || e.Message != want[1] {
			t.Errorf("error = %#v, want %v", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: paypal.Name, ID: "order-1", OrderID: "42", Amount: dollars}

func captured(status, value string) string {
	return `{"id":"order-1","status":"COMPLETED","payer":{"email_address":"buyer@example.test","payer_id":"P1"},` +
		`"purchase_units":[{"payments":{"captures":[{"id":"capture-1","status":"` + status + `",` +
		`"amount":{"currency_code":"USD","value":"` + value + `"}}]}}]}`
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(captureURL, http.StatusCreated, captured("COMPLETED", "10.50"))

	receipt, err := g.Verify(context.Background(), tx, url.Values{"token": {"order-1"}, "PayerID": {"P1"}})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{"orderId": "order-1", "status": "COMPLETED", "captureStatus": "COMPLETED", "payerId": "P1", "payerEmail": "buyer@example.test"}
	if receipt.ReferenceID != "capture-1" || !reflect.DeepEqual(receipt.Details, want) {
		t.Errorf("receipt = %+v, want the details %v", receipt, want)
	}
	if body := string(server.Request(1).Body); body != "{}" {
		t.Errorf("capture = %s", body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		status int
		answer string
		want   error
		code   string
	}{
		"of another":        {params: url.Values{"token": {"order-2"}}, want: gopay.ErrMismatch},
		"not approved":      {status: 422, answer: `{"name":"UNPROCESSABLE_ENTITY","details":[{"issue":"ORDER_NOT_APPROVED","description":"Payer has not yet approved the Order for payment."}]}`, want: gopay.ErrNotPaid, code: "ORDER_NOT_APPROVED"},
		"pending":           {status: 201, answer: captured("PENDING", "10.50"), want: gopay.ErrPending},
		"declined":          {status: 201, answer: captured("DECLINED", "10.50"), want: gopay.ErrNotPaid},
		"of another amount": {status: 201, answer: captured("COMPLETED", "9.50"), want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(captureURL, test.status, test.answer)
			}
			params := test.params
			if params == nil {
				params = url.Values{"token": {"order-1"}}
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, paypal.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestVerifyGivesTheReceiptOfAnOrderCapturedBefore(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(captureURL, http.StatusUnprocessableEntity, `{"name":"UNPROCESSABLE_ENTITY","details":[{"issue":"ORDER_ALREADY_CAPTURED"}]}`)
	server.JSON(orderURL, http.StatusOK, captured("COMPLETED", "10.50"))

	receipt, err := g.Verify(context.Background(), tx, url.Values{"token": {"order-1"}})

	if !errors.Is(err, gopay.ErrAlreadyVerified) || receipt == nil || receipt.ReferenceID != "capture-1" {
		t.Errorf("verify again = %+v, %v; want the receipt and ErrAlreadyVerified", receipt, err)
	}
}

func TestRefund(t *testing.T) {
	paid := tx
	paid.ReferenceID = "capture-1"
	for name, refund := range map[string]func(*paypal.Gateway) (*gopay.Receipt, error){
		"whole": func(g *paypal.Gateway) (*gopay.Receipt, error) { return g.Refund(context.Background(), paid) },
		"part": func(g *paypal.Gateway) (*gopay.Receipt, error) {
			return g.RefundPartially(context.Background(), paid, gopay.Money{Value: 500, Currency: "USD"})
		},
	} {
		g, server := newGateway(t)
		server.JSON(refundURL, http.StatusCreated, `{"id":"refund-1","status":"COMPLETED"}`)

		receipt, err := refund(g)
		if err != nil {
			t.Fatal(err)
		}

		if receipt.Details["refundId"] != "refund-1" || receipt.Details["refundStatus"] != "COMPLETED" {
			t.Errorf("%s: receipt = %+v", name, receipt)
		}
		want := map[string]any{}
		if name == "part" {
			want["amount"] = map[string]any{"currency_code": "USD", "value": "5.00"}
		}
		if body := server.Request(1).JSON(t); !reflect.DeepEqual(body, want) {
			t.Errorf("%s: refund = %v, want %v", name, body, want)
		}
	}
	g, _ := newGateway(t)
	if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("refund without a capture: error %v, want ErrMissingData", err)
	}
	_, err := g.RefundPartially(context.Background(), paid, gopay.Money{Value: 500, Currency: "EUR"})
	if e := gatewaytest.Error(t, err, paypal.Name, gopay.OpRefundPartially); !errors.Is(e, gopay.ErrInvalidAmount) {
		t.Errorf("refund of euros: error %v, want ErrInvalidAmount", err)
	}
}

func TestInquire(t *testing.T) {
	for answer, want := range map[string]gopay.Status{
		`{"id":"order-1","status":"CREATED"}`:   gopay.StatusPending,
		`{"id":"order-1","status":"APPROVED"}`:  gopay.StatusPaid,
		`{"id":"order-1","status":"VOIDED"}`:    gopay.StatusCanceled,
		captured("COMPLETED", "10.50"):          gopay.StatusSettled,
		captured("PENDING", "10.50"):            gopay.StatusPending,
		captured("REFUNDED", "10.50"):           gopay.StatusRefunded,
		captured("PARTIALLY_REFUNDED", "10.50"): gopay.StatusSettled,
		captured("DECLINED", "10.50"):           gopay.StatusFailed,
	} {
		g, server := newGateway(t)
		server.JSON(orderURL, http.StatusOK, answer)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want {
			t.Errorf("%s: status = %v, want %v", answer, inquiry.Status, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(paypal.Gateway).Name(); got != paypal.Name {
		t.Errorf("Name() = %q, want %q", got, paypal.Name)
	}
}

var (
	_ gopay.Gateway         = (*paypal.Gateway)(nil)
	_ gopay.Inquirer        = (*paypal.Gateway)(nil)
	_ gopay.Refunder        = (*paypal.Gateway)(nil)
	_ gopay.PartialRefunder = (*paypal.Gateway)(nil)
)
