package cryptomus_test

import (
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/cryptomus"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	paymentURL = "POST api.cryptomus.com/v1/payment"
	infoURL    = "POST api.cryptomus.com/v1/payment/info"
)

func newGateway(t *testing.T) (*cryptomus.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := cryptomus.New(cryptomus.Config{
		MerchantID: "M1", APIKey: "K1", CallbackURL: "https://shop.test/back", WebhookURL: "https://shop.test/hook", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := cryptomus.New(cryptomus.Config{MerchantID: "M1"}); err == nil {
		t.Error("New without a key: no error")
	}
}

func sign(body []byte) string {
	sum := md5.Sum([]byte(base64.StdEncoding.EncodeToString(body) + "K1"))
	return hex.EncodeToString(sum[:])
}

var dollars = gopay.Money{Value: 1050, Currency: "USD"}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(paymentURL, http.StatusOK, `{"state":0,"result":{"uuid":"invoice-uuid","url":"https://pay.cryptomus.com/pay/invoice-uuid","payment_status":"check"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars, OrderID: "order-42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: cryptomus.Name, ID: "invoice-uuid", OrderID: "order-42", Amount: dollars}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://pay.cryptomus.com/pay/invoice-uuid" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	wantBody := map[string]any{"amount": "10.50", "currency": "USD", "order_id": "order-42", "url_return": "https://shop.test/back",
		"url_success": "https://shop.test/back", "url_callback": "https://shop.test/hook"}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v, want %v", body, wantBody)
	}
	if request.Header.Get("merchant") != "M1" || request.Header.Get("sign") != sign(request.Body) {
		t.Errorf("merchant = %q, sign = %q", request.Header.Get("merchant"), request.Header.Get("sign"))
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string]string{
		`{"state":1,"message":"Merchant not found"}`:                 "Merchant not found",
		`{"state":1,"errors":{"amount":["validation.numeric"]}}`:     "amount: validation.numeric",
		`{"state":1,"errors":{"amount":["a","b"],"currency":["c"]}}`: "amount: a; amount: b; currency: c",
	} {
		g, server := newGateway(t)
		server.JSON(paymentURL, http.StatusUnprocessableEntity, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: dollars})

		if e := gatewaytest.Error(t, err, cryptomus.Name, gopay.OpPurchase); e.Code != "422" || e.Message != want {
			t.Errorf("error = %#v, want the message %s", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: cryptomus.Name, ID: "invoice-uuid", OrderID: "order-42", Amount: dollars}

func info(status string) string {
	return `{"state":0,"result":{"uuid":"invoice-uuid","order_id":"order-42","payment_status":"` + status + `","txid":"0xabc","amount":"10.50","currency":"USD"}}`
}

func TestVerify(t *testing.T) {
	for _, status := range []string{"paid", "paid_over"} {
		g, server := newGateway(t)
		server.JSON(infoURL, http.StatusOK, info(status))

		receipt, err := g.Verify(context.Background(), tx, nil)
		if err != nil {
			t.Fatal(err)
		}

		if receipt.ReferenceID != "0xabc" || receipt.Details["payment_status"] != status {
			t.Errorf("receipt = %+v", receipt)
		}
		if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"uuid": "invoice-uuid"}) {
			t.Errorf("info = %v", body)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	for status, want := range map[string]error{
		"process": gopay.ErrPending, "check": gopay.ErrPending, "confirm_check": gopay.ErrPending, "wrong_amount_waiting": gopay.ErrPending,
		"locked": gopay.ErrPending, "wrong_amount": gopay.ErrNotPaid, "cancel": gopay.ErrNotPaid, "fail": gopay.ErrNotPaid, "system_fail": gopay.ErrNotPaid,
	} {
		g, server := newGateway(t)
		server.JSON(infoURL, http.StatusOK, info(status))

		_, err := g.Verify(context.Background(), tx, nil)

		if e := gatewaytest.Error(t, err, cryptomus.Name, gopay.OpVerify); !errors.Is(err, want) || e.Code != status {
			t.Errorf("%s: error = %#v, want %v", status, e, want)
		}
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"paid": gopay.StatusSettled, "paid_over": gopay.StatusSettled, "check": gopay.StatusPending, "cancel": gopay.StatusCanceled,
		"fail": gopay.StatusFailed, "refund_paid": gopay.StatusRefunded, "refund_process": gopay.StatusSettled, "new": gopay.StatusUnknown,
	} {
		g, server := newGateway(t)
		server.JSON(infoURL, http.StatusOK, info(status))

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want {
			t.Errorf("%s: status = %v, want %v", status, inquiry.Status, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(cryptomus.Gateway).Name(); got != cryptomus.Name {
		t.Errorf("Name() = %q, want %q", got, cryptomus.Name)
	}
}

var (
	_ gopay.Gateway  = (*cryptomus.Gateway)(nil)
	_ gopay.Inquirer = (*cryptomus.Gateway)(nil)
)
