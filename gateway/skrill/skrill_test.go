package skrill_test

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/skrill"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	payURL   = "POST pay.skrill.com/{$}"
	queryURL = "POST www.skrill.com/app/query.pl"
	session  = "0eb5d0f6b94badfeae5b0364b26d0288"
)

func newGateway(t *testing.T) (*skrill.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := skrill.New(skrill.Config{
		MerchantEmail: "merchant@example.test", MQIPassword: "the-mqi-password",
		CallbackURL: "https://shop.test/back", WebhookURL: "https://shop.test/hook", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	for _, cfg := range []skrill.Config{{MQIPassword: "p"}, {MerchantEmail: "merchant@example.test"}} {
		if _, err := skrill.New(cfg); err == nil {
			t.Errorf("New(%+v): no error", cfg)
		}
	}
}

var euros = gopay.Money{Value: 1750, Currency: "EUR"}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Text(payURL, http.StatusOK, "text/html", session)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: euros, OrderID: "order-1", Payer: gopay.Payer{Email: "payer@example.test"}})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: skrill.Name, ID: "order-1", OrderID: "order-1", Amount: euros}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://pay.skrill.com", Fields: map[string]string{"sid": session}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	wantForm := url.Values{
		"prepare_only": {"1"}, "pay_to_email": {"merchant@example.test"}, "transaction_id": {"order-1"}, "amount": {"17.5"},
		"currency": {"EUR"}, "language": {"EN"}, "return_url": {"https://shop.test/back"}, "cancel_url": {"https://shop.test/back"},
		"status_url": {"https://shop.test/hook"}, "pay_from_email": {"payer@example.test"},
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
		t.Errorf("request = %v\nwant %v", form, wantForm)
	}
}

func TestPurchaseAmounts(t *testing.T) {
	for _, test := range []struct {
		amount gopay.Money
		want   string
	}{
		{gopay.Money{Value: 1700, Currency: "EUR"}, "17"},
		{gopay.Money{Value: 1000, Currency: "JPY"}, "1000"},
		{gopay.Money{Value: 17500, Currency: "BHD"}, "17.5"},
	} {
		g, server := newGateway(t)
		server.Text(payURL, http.StatusOK, "text/html", session)

		if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: test.amount}); err != nil {
			t.Fatal(err)
		}

		if got := server.Request(0).Form(t).Get("amount"); got != test.want {
			t.Errorf("amount of %v = %s, want %s", test.amount, got, test.want)
		}
	}
	g, _ := newGateway(t)
	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Money{Value: 17505, Currency: "BHD"}})
	if gatewaytest.Error(t, err, skrill.Name, gopay.OpPurchase); !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("error = %v, want %v for an amount of three decimals", err, gopay.ErrInvalidAmount)
	}
}

func TestPurchaseFails(t *testing.T) {
	for _, test := range []struct {
		status        int
		body          string
		code, message string
	}{
		{http.StatusOK, "<html>error</html>", "200", "the gateway did not prepare a payment session"},
		{http.StatusBadRequest, `{"code":"BAD_REQUEST","message":"Invalid amount"}`, "BAD_REQUEST", "Invalid amount"},
	} {
		g, server := newGateway(t)
		server.Text(payURL, test.status, "text/html", test.body)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: euros})

		if e := gatewaytest.Error(t, err, skrill.Name, gopay.OpPurchase); e.Code != test.code || e.Message != test.message {
			t.Errorf("error = %#v, want %s: %s", e, test.code, test.message)
		}
	}
}

var tx = gopay.Transaction{Gateway: skrill.Name, ID: "order-1", OrderID: "order-1", Amount: gopay.Money{Value: 1700, Currency: "EUR"}}

func answer(status, amount, currency string) string {
	return "200\t\tOK\nstatus=" + status + "&merchant_id=9999981&mb_transaction_id=101149910&currency=" + currency + "&amount=" + amount +
		"&transaction_id=order-1&pay_from_email=payer%40example.com&mb_currency=EUR"
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.Text(queryURL, http.StatusOK, "text/html", answer("2", "17.00", "eur"))

	receipt, err := g.Verify(context.Background(), tx, url.Values{"transaction_id": {"order-1"}, "msid": {"the-msid"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "101149910" || receipt.Details["pay_from_email"] != "payer@example.com" {
		t.Errorf("receipt = %+v", receipt)
	}
	sum := md5.Sum([]byte("the-mqi-password"))
	request := server.Request(0)
	want := url.Values{"action": {"status_trn"}, "email": {"merchant@example.test"}, "password": {hex.EncodeToString(sum[:])}, "trn_id": {"order-1"}}
	if form := request.Form(t); !reflect.DeepEqual(form, want) || request.Header.Get("Accept") != "text/html" {
		t.Errorf("query = %v with %q, want %v", form, request.Header.Get("Accept"), want)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params        url.Values
		answer        string
		want          error
		code, message string
	}{
		"of another":          {params: url.Values{"transaction_id": {"order-2"}}, want: gopay.ErrMismatch},
		"pending":             {answer: answer("0", "17", "EUR"), want: gopay.ErrPending, code: "0", message: "The payment is pending."},
		"canceled":            {answer: answer("-1", "17", "EUR"), want: gopay.ErrNotPaid, code: "-1", message: "The payment was cancelled."},
		"failed":              {answer: answer("-2", "17", "EUR"), want: gopay.ErrNotPaid, code: "-2", message: "The payment failed."},
		"charged back":        {answer: answer("-3", "17", "EUR"), want: gopay.ErrNotPaid, code: "-3", message: "The payment was charged back."},
		"of another amount":   {answer: answer("2", "250", "EUR"), want: gopay.ErrMismatch, message: "the payment of 250.00 EUR does not pay the invoice of 17.00 EUR"},
		"in another currency": {answer: answer("2", "17", "USD"), want: gopay.ErrMismatch, message: "the payment of 17.00 USD does not pay the invoice of 17.00 EUR"},
		"refused":             {answer: "403\t\tTransaction not found: order-1\n", code: "403", message: "Transaction not found: order-1"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.Text(queryURL, http.StatusOK, "text/html", test.answer)
			}

			_, err := g.Verify(context.Background(), tx, test.params)

			e := gatewaytest.Error(t, err, skrill.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code || test.message != "" && e.Message != test.message {
				t.Errorf("error = %#v, want %v with the code %q and the message %q", e, test.want, test.code, test.message)
			}
		})
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"2": gopay.StatusSettled, "0": gopay.StatusPending, "-1": gopay.StatusCanceled, "-2": gopay.StatusFailed, "-3": gopay.StatusRefunded, "9": gopay.StatusUnknown,
	} {
		g, server := newGateway(t)
		server.Text(queryURL, http.StatusOK, "text/html", answer(status, "17", "EUR"))

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want || inquiry.Details["mb_transaction_id"] != "101149910" {
			t.Errorf("%s: inquiry = %+v, want %v", status, inquiry, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(skrill.Gateway).Name(); got != skrill.Name {
		t.Errorf("Name() = %q, want %q", got, skrill.Name)
	}
}

var (
	_ gopay.Gateway  = (*skrill.Gateway)(nil)
	_ gopay.Inquirer = (*skrill.Gateway)(nil)
)
