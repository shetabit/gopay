package digipay_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/digipay"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	oauthURL   = "POST api.mydigipay.com/digipay/api/oauth/token"
	ticketURL  = "POST api.mydigipay.com/digipay/api/tickets/business"
	verifyURL  = "POST api.mydigipay.com/digipay/api/purchases/verify"
	deliverURL = "POST api.mydigipay.com/digipay/api/purchases/deliver"
	reverseURL = "POST api.mydigipay.com/digipay/api/reverse"
	refundsURL = "POST api.mydigipay.com/digipay/api/refunds"
)

func newGateway(t *testing.T) (*digipay.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(oauthURL, http.StatusOK, `{"access_token":"AT1","expires_in":3600}`)
	g, err := digipay.New(digipay.Config{
		ClientID: "C1", ClientSecret: "S1", Username: "U1", Password: "P1",
		CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := digipay.New(digipay.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a client: no error")
	}
}

var invoice = gopay.Invoice{Amount: gopay.Rials(15000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"}}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(ticketURL, http.StatusOK, `{"ticket":"TK1","redirectUrl":"https://mydigipay.com/pay/TK1","result":{"status":0}}`)

	checkout, err := g.Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: digipay.Name, ID: "TK1", OrderID: "42", Amount: gopay.Rials(15000), Kind: "11"}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://mydigipay.com/pay/TK1" {
		t.Errorf("redirect = %+v", r)
	}
	oauth := server.Request(0)
	wantForm := url.Values{"username": {"U1"}, "password": {"P1"}, "grant_type": {"password"}}
	if form := oauth.Multipart(t); !reflect.DeepEqual(form, wantForm) || oauth.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("C1:S1")) {
		t.Errorf("oauth = %v with %q", form, oauth.Header.Get("Authorization"))
	}
	request := server.Request(1)
	wantBody := map[string]any{"amount": float64(15000), "cellNumber": "09121234567", "providerId": "42", "callbackUrl": "https://shop.test/back"}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
	for name, want := range map[string]string{"Authorization": "Bearer AT1", "Agent": "WEB", "Digipay-Version": "2022-02-02"} {
		if got := request.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if q := request.Query(); q.Get("type") != "11" {
		t.Errorf("query = %v", q)
	}
}

func TestPurchaseWithOptions(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(ticketURL, http.StatusOK, `{"ticket":"TK1","redirectUrl":"https://mydigipay.com/pay/TK1"}`)
	inv := invoice
	inv.Options = []gopay.Option{
		digipay.TicketType(5), digipay.Agent("ANDROID"), digipay.PreferredGateway(2),
		digipay.Basket(`{"basketId":"B1","items":[]}`), digipay.Splits(`[{"amount":15000}]`),
	}

	checkout, err := g.Purchase(context.Background(), inv)
	if err != nil {
		t.Fatal(err)
	}

	request := server.Request(1)
	body := request.JSON(t)
	if body["preferredGateway"] != float64(2) || !reflect.DeepEqual(body["basketDetailsDto"], map[string]any{"basketId": "B1", "items": []any{}}) ||
		!reflect.DeepEqual(body["splitDetailsList"], []any{map[string]any{"amount": float64(15000)}}) {
		t.Errorf("request = %v", body)
	}
	if request.Query().Get("type") != "5" || request.Header.Get("Agent") != "ANDROID" || checkout.Transaction.Kind != "5" {
		t.Errorf("type = %s, agent = %s, kind = %s", request.Query().Get("type"), request.Header.Get("Agent"), checkout.Transaction.Kind)
	}
}

func TestPurchaseNeedsTheMobile(t *testing.T) {
	g, server := newGateway(t)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(15000)})

	if !errors.Is(err, gopay.ErrMissingData) || len(server.Requests()) != 0 {
		t.Errorf("error = %v, want ErrMissingData without a request", err)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(ticketURL, http.StatusBadRequest, `{"result":{"status":9011,"message":"the amount is not valid"}}`)

	_, err := g.Purchase(context.Background(), invoice)

	if e := gatewaytest.Error(t, err, digipay.Name, gopay.OpPurchase); e.Code != "9011" || e.Message != "the amount is not valid" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: digipay.Name, ID: "TK1", OrderID: "42", Amount: gopay.Rials(15000), Kind: "11"}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"trackingCode":"TR1","amount":15000,"result":{"status":0}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"type": {"5"}, "trackingCode": {"TR1"}, "providerId": {"42"}, "amount": {"15000"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "TR1" || receipt.Kind != "5" || receipt.Details["trackingCode"] != "TR1" {
		t.Errorf("receipt = %+v, want the reference and the kind of the payment", receipt)
	}
	request := server.Request(1)
	if body := request.JSON(t); !reflect.DeepEqual(body, map[string]any{"trackingCode": "TR1", "providerId": "42"}) || request.Query().Get("type") != "5" {
		t.Errorf("request = %v?%s", body, request.RawQuery)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
	}{
		"without tracking":        {params: url.Values{"type": {"11"}}, want: gopay.ErrMissingData},
		"of another order":        {params: url.Values{"trackingCode": {"TR1"}, "providerId": {"43"}}, want: gopay.ErrMismatch},
		"of another amount":       {params: url.Values{"trackingCode": {"TR1"}, "amount": {"9000"}}, want: gopay.ErrMismatch},
		"verified another amount": {answer: `{"trackingCode":"TR1","amount":9000,"result":{"status":0}}`, want: gopay.ErrMismatch},
		"refused":                 {answer: `{"result":{"status":9000,"message":"not verified"}}`},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = url.Values{"type": {"11"}, "trackingCode": {"TR1"}}
			}

			_, err := g.Verify(context.Background(), tx, params)

			gatewaytest.Error(t, err, digipay.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
		})
	}
}

var verified = func() gopay.Transaction {
	v := tx
	v.Kind, v.ReferenceID = "5", "TR1"
	return v
}()

func TestDeliver(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(deliverURL, http.StatusOK, `{"result":{"status":0}}`)
	date := time.Date(2026, 12, 18, 10, 30, 0, 250e6, time.UTC)

	receipt, err := g.Deliver(context.Background(), verified, digipay.Delivery{InvoiceNumber: "INV1", Date: date, Products: []string{"a book"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "TR1" {
		t.Errorf("receipt = %+v", receipt)
	}
	request := server.Request(1)
	wantBody := map[string]any{"invoiceNumber": "INV1", "deliveryDate": float64(date.UnixMilli()), "trackingCode": "TR1", "products": []any{"a book"}}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Query().Get("type") != "5" {
		t.Errorf("request = %v?%s", body, request.RawQuery)
	}
}

func TestDeliverFails(t *testing.T) {
	g, server := newGateway(t)
	products := []string{"a book"}
	if _, err := g.Deliver(context.Background(), verified, digipay.Delivery{}); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("delivery without products: error %v, want ErrMissingData", err)
	}
	if _, err := g.Deliver(context.Background(), tx, digipay.Delivery{Products: products}); err == nil {
		t.Error("delivery of a payment not in installments: no error")
	}
	if len(server.Requests()) != 0 {
		t.Errorf("requests = %d, want none", len(server.Requests()))
	}
}

func TestRefund(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(reverseURL, http.StatusOK, `{"result":{"status":0}}`)

	if _, err := g.Refund(context.Background(), verified); err != nil {
		t.Fatal(err)
	}

	request := server.Request(1)
	if body := request.JSON(t); !reflect.DeepEqual(body, map[string]any{"trackingCode": "TR1", "providerId": "42"}) || request.Query().Get("type") != "5" {
		t.Errorf("request = %v?%s", body, request.RawQuery)
	}
}

func TestRefundPartially(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(refundsURL, http.StatusOK, `{"result":{"status":0}}`)

	receipt, err := g.RefundPartially(context.Background(), verified, gopay.Rials(5000))
	if err != nil {
		t.Fatal(err)
	}

	body := server.Request(1).JSON(t)
	refundID, _ := body["providerId"].(string)
	if body["amount"] != float64(5000) || body["saleTrackingCode"] != "TR1" || refundID == "" || refundID == "42" {
		t.Errorf("request = %v, want a refund of its own id", body)
	}
	if receipt.Details["providerId"] != refundID {
		t.Errorf("receipt = %+v, want the id of the refund", receipt)
	}

	for _, amount := range []gopay.Money{gopay.Rials(0), gopay.Rials(15001), {Value: 100, Currency: "USD"}} {
		_, err := g.RefundPartially(context.Background(), verified, amount)
		if e := gatewaytest.Error(t, err, digipay.Name, gopay.OpRefundPartially); !errors.Is(e, gopay.ErrInvalidAmount) {
			t.Errorf("refund of %v: error %v, want ErrInvalidAmount", amount, err)
		}
	}
}

func TestFollowUpsNeedTheKindAndTheReference(t *testing.T) {
	g, _ := newGateway(t)
	for _, tx := range []gopay.Transaction{tx, {Gateway: digipay.Name, ID: "TK1", OrderID: "42", ReferenceID: "TR1"}} {
		if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
			t.Errorf("refund of %+v: error %v, want ErrMissingData", tx, err)
		}
	}
}

func TestTheOptionsAreJSON(t *testing.T) {
	if _, err := json.Marshal(digipay.Basket(`{`)); err == nil {
		t.Error("a basket of bad JSON: no error")
	}
}

func TestName(t *testing.T) {
	if got := new(digipay.Gateway).Name(); got != digipay.Name {
		t.Errorf("Name() = %q, want %q", got, digipay.Name)
	}
}

var (
	_ gopay.Gateway         = (*digipay.Gateway)(nil)
	_ gopay.Refunder        = (*digipay.Gateway)(nil)
	_ gopay.PartialRefunder = (*digipay.Gateway)(nil)
)
