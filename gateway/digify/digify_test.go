package digify_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/digify"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	createURL = "POST digify.test/orders/api/v1/create-order/"
	verifyURL = "POST digify.test/orders/api/v1/manager/order-1/verify/"
)

var now = time.Unix(1766300000, 0)

func newGateway(t *testing.T) (*digify.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := digify.New(digify.Config{BaseURL: "https://digify.test/", APIKey: "K1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	digify.SetNow(g, func() time.Time { return now })
	return g, server
}

func TestNewNeedsTheGateway(t *testing.T) {
	if _, err := digify.New(digify.Config{APIKey: "K1"}); err == nil {
		t.Error("New without a base URL: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(createURL, http.StatusCreated, `{"order_uuid":"order-1","order_start_url":"https://digify.test/pay/order-1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Rials(9000), OrderID: "42",
		Options: []gopay.Option{digify.Discount(gopay.Rials(1000)), digify.Items(`[{"title":"a book","count":1}]`)},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: digify.Name, ID: "order-1", OrderID: "42", Amount: gopay.Rials(9000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://digify.test/pay/order-1" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"merchant_unique_id": "42", "merchant_order_id": "42", "main_amount": float64(10000), "discount_amount": float64(1000),
		"loyalty_amount": float64(0), "tax_amount": float64(0), "final_amount": float64(9000), "callback_url": "https://shop.test/back",
		"reservation_expired_at": float64(now.Add(20 * time.Minute).Unix()), "items": []any{map[string]any{"title": "a book", "count": float64(1)}},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Api-Key K1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseWithoutOptions(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(createURL, http.StatusCreated, `{"order_uuid":"order-1","order_start_url":"https://digify.test/pay/order-1"}`)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(9000)}); err != nil {
		t.Fatal(err)
	}

	body := server.Request(0).JSON(t)
	if body["main_amount"] != float64(9000) || body["discount_amount"] != float64(0) || !reflect.DeepEqual(body["items"], []any{}) {
		t.Errorf("request = %v", body)
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string]string{
		`{"non_field_errors":["the amount is not valid"]}`: "the amount is not valid",
		`{"detail":"the key is wrong"}`:                    "the key is wrong",
		`{}`:                                               "خطا در ارتباط با سرویس دیجیفای",
	} {
		g, server := newGateway(t)
		server.JSON(createURL, http.StatusBadRequest, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(9000)})

		if e := gatewaytest.Error(t, err, digify.Name, gopay.OpPurchase); e.Code != "400" || e.Message != want {
			t.Errorf("error = %#v, want the message %s", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: digify.Name, ID: "order-1", OrderID: "42", Amount: gopay.Rials(9000)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"is_paid":true,"status":9,"reference_code":"ref-1","final_amount":9000}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"order_uuid": {"order-1"}, "merchant_order_id": {"42"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "ref-1" || receipt.Details["final_amount"] != "9000" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"merchant_unique_id": "42"}) {
		t.Errorf("verification = %v", body)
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
		"of another":        {params: url.Values{"order_uuid": {"order-2"}}, want: gopay.ErrMismatch},
		"of another order":  {params: url.Values{"order_uuid": {"order-1"}, "merchant_order_id": {"43"}}, want: gopay.ErrMismatch},
		"not paid":          {status: 200, answer: `{"is_paid":false,"status":3,"status_display":"the order was canceled"}`, want: gopay.ErrNotPaid, code: "3"},
		"not found":         {status: 404, answer: `{"detail":"the order was not found"}`, code: "404"},
		"of another amount": {status: 200, answer: `{"is_paid":true,"status":9,"final_amount":5000}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, test.status, test.answer)
			}
			params := test.params
			if params == nil {
				params = url.Values{"order_uuid": {"order-1"}}
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, digify.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(digify.Gateway).Name(); got != digify.Name {
		t.Errorf("Name() = %q, want %q", got, digify.Name)
	}
}

var _ gopay.Gateway = (*digify.Gateway)(nil)
