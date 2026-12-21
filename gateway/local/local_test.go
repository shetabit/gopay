package local_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/local"
)

func newGateway(t *testing.T) *local.Gateway {
	t.Helper()
	g, err := local.New(local.Config{PageURL: "https://shop.test/gopay/local", CallbackURL: "https://shop.test/back"})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNewNeedsThePageURL(t *testing.T) {
	if _, err := local.New(local.Config{}); err == nil {
		t.Error("New without a page URL: no error")
	}
}

func TestPurchaseSendsThePayerToThePage(t *testing.T) {
	g := newGateway(t)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	tx := checkout.Transaction
	if tx.Gateway != local.Name || tx.OrderID != "42" || tx.Amount != gopay.Tomans(1500) {
		t.Errorf("transaction = %+v", tx)
	}
	if !regexp.MustCompile(`^[1-9][0-9]{6}$`).MatchString(tx.ID) {
		t.Errorf("transaction id = %q, want a number of 7 digits", tx.ID)
	}
	redirect := checkout.Redirect
	page, err := url.Parse(redirect.URL)
	if err != nil {
		t.Fatal(err)
	}
	if redirect.Method != http.MethodGet || page.Scheme+"://"+page.Host+page.Path != "https://shop.test/gopay/local" {
		t.Errorf("redirect = %s %s", redirect.Method, redirect.URL)
	}
	want := url.Values{
		"transaction": {tx.ID},
		"order":       {"42"},
		"amount":      {"15000 IRR"},
		"callback":    {"https://shop.test/back"},
	}
	if got := page.Query(); got.Encode() != want.Encode() {
		t.Errorf("page query = %v, want %v", got, want)
	}
}

func TestPurchaseUsesTheCallbackURLOfTheInvoice(t *testing.T) {
	checkout, err := newGateway(t).Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Rials(1000), CallbackURL: "https://shop.test/order/42",
	})
	if err != nil {
		t.Fatal(err)
	}
	page, _ := url.Parse(checkout.Redirect.URL)
	if got := page.Query().Get("callback"); got != "https://shop.test/order/42" {
		t.Errorf("callback = %q", got)
	}
	if checkout.Transaction.OrderID == "" {
		t.Error("the transaction has no order id")
	}
}

func TestPurchaseFails(t *testing.T) {
	tests := []struct {
		name string
		inv  gopay.Invoice
		want error
	}{
		{"on purpose", gopay.Invoice{Amount: gopay.Rials(1000), Options: []gopay.Option{local.Fail("خطای تست")}}, nil},
		{"for nothing to pay", gopay.Invoice{Amount: gopay.Rials(0)}, gopay.ErrInvalidAmount},
		{"for the options of other gateways", gopay.Invoice{
			Amount: gopay.Rials(1000), Options: []gopay.Option{otherOption{}},
		}, gopay.ErrUnsupportedOption},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newGateway(t).Purchase(context.Background(), tt.inv)

			var gatewayErr *gopay.Error
			if !errors.As(err, &gatewayErr) || gatewayErr.Op != gopay.OpPurchase || gatewayErr.Gateway != local.Name {
				t.Fatalf("error = %v, want a purchase error of the local gateway", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("error = %v, want %v", err, tt.want)
			}
			if tt.want == nil && gatewayErr.Message != "خطای تست" {
				t.Errorf("message = %q, want the one of the option", gatewayErr.Message)
			}
		})
	}
}

func TestPurchaseNeedsACallbackURL(t *testing.T) {
	g, err := local.New(local.Config{PageURL: "/gopay/local"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Rials(1000)})

	if !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("error = %v, want ErrMissingData", err)
	}
}

type otherOption struct{}

func (otherOption) Gateway() string { return "zarinpal" }

func TestVerify(t *testing.T) {
	tx := gopay.Transaction{Gateway: local.Name, ID: "1234567", OrderID: "42", Amount: gopay.Rials(1000)}
	tests := []struct {
		name   string
		params url.Values
		want   error
	}{
		{"paid", url.Values{"transactionId": {"1234567"}}, nil},
		{"canceled", url.Values{"transactionId": {"1234567"}, "cancel": {"true"}}, gopay.ErrNotPaid},
		{"not sent back", url.Values{}, gopay.ErrNotPaid},
		{"another transaction", url.Values{"transactionId": {"7654321"}}, gopay.ErrMismatch},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			receipt, err := newGateway(t).Verify(context.Background(), tx, tt.params)

			if tt.want != nil {
				if !errors.Is(err, tt.want) {
					t.Errorf("error = %v, want %v", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := tx
			want.ReferenceID = "1234567"
			if receipt.Transaction != want {
				t.Errorf("receipt transaction = %+v, want %+v", receipt.Transaction, want)
			}
		})
	}
}

func TestThePageLetsThePayerPayOrCancel(t *testing.T) {
	g := newGateway(t)
	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(150000), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest(http.MethodGet, checkout.Redirect.URL, nil))

	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("status %d, Content-Type %q", w.Code, w.Header().Get("Content-Type"))
	}
	page := w.Body.String()
	id := checkout.Transaction.ID
	for _, want := range []string{
		`<html lang="fa" dir="rtl">`,
		"درگاه پرداخت تست",
		"<dd>42</dd>",
		"<dd>1,500,000 IRR</dd>",
		`<form method="post" action="https://shop.test/back">`,
		`<input type="hidden" name="transactionId" value="` + id + `">`,
		`<input type="hidden" name="cancel" value="true">`,
		"پرداخت موفق",
		"پرداخت ناموفق",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %s:\n%s", want, page)
		}
	}
}

func TestThePageUsesTheTextsOfTheConfig(t *testing.T) {
	g, err := local.New(local.Config{PageURL: "/pay", Title: "Test gateway", PayButton: "Pay", CancelButton: "Cancel"})
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	g.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		"/pay?transaction=1&order=42&amount=10.00+USD&callback=%2Fback", nil))

	for _, want := range []string{"Test gateway", ">Pay<", ">Cancel<"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("the page lacks %s:\n%s", want, w.Body.String())
		}
	}
}

func TestThePageRefusesRequestsWithoutAPayment(t *testing.T) {
	w := httptest.NewRecorder()
	newGateway(t).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/gopay/local?order=42", nil))

	if w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestName(t *testing.T) {
	if got := new(local.Gateway).Name(); got != local.Name {
		t.Errorf("Name() = %q, want %q", got, local.Name)
	}
}

var _ gopay.Gateway = (*local.Gateway)(nil)
