package zibal_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/zibal"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	requestURL = "POST gateway.zibal.ir/v1/request"
	verifyURL  = "POST gateway.zibal.ir/v1/verify"
	inquiryURL = "POST gateway.zibal.ir/v1/inquiry"
)

func newGateway(t *testing.T, cfg zibal.Config) (*zibal.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	cfg.CallbackURL = "https://shop.test/back"
	cfg.HTTPClient = server.Client()
	if cfg.MerchantID == "" && !cfg.Sandbox {
		cfg.MerchantID = "M1"
	}
	g, err := zibal.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchantID(t *testing.T) {
	if _, err := zibal.New(zibal.Config{}); err == nil {
		t.Error("New without a merchant id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, zibal.Config{Referer: "https://shop.test"})
	server.JSON(requestURL, http.StatusOK, `{"result":100,"trackId":1234567,"message":"success"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Description: "a book",
		Payer: gopay.Payer{Mobile: "09121234567", NationalCode: "0012345678", Cards: []string{"6037991234567890", "6219861234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: zibal.Name, ID: "1234567", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://gateway.zibal.ir/start/1234567" {
		t.Errorf("redirect = %+v", r)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"merchant": "M1", "amount": float64(15000), "callbackUrl": "https://shop.test/back", "description": "a book",
		"mobile": "09121234567", "orderId": "42", "nationalCode": "0012345678",
		"allowedCards": []any{"6037991234567890", "6219861234567890"},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Referer") != "https://shop.test" {
		t.Errorf("request = %v with the referer %q\nwant %v", body, request.Header.Get("Referer"), wantBody)
	}
}

func TestPurchaseDirectly(t *testing.T) {
	g, server := newGateway(t, zibal.Config{Direct: true})
	server.JSON(requestURL, http.StatusOK, `{"result":100,"trackId":7}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if err != nil {
		t.Fatal(err)
	}

	if got := checkout.Redirect.URL; got != "https://gateway.zibal.ir/start/7/direct" {
		t.Errorf("url = %s", got)
	}
	if desc := server.Request(0).JSON(t)["description"]; desc != "payment using zibal" {
		t.Errorf("description = %v", desc)
	}
}

func TestPurchaseInTheSandbox(t *testing.T) {
	g, server := newGateway(t, zibal.Config{Sandbox: true})
	server.JSON(requestURL, http.StatusOK, `{"result":100,"trackId":7}`)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)}); err != nil {
		t.Fatal(err)
	}

	if merchant := server.Request(0).JSON(t)["merchant"]; merchant != "zibal" {
		t.Errorf("merchant = %v, want the test merchant", merchant)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t, zibal.Config{})
	server.Sequence(requestURL,
		gatewaytest.Answer{Status: http.StatusOK, Body: `{"result":102,"message":"merchant not found"}`},
		gatewaytest.Answer{Status: http.StatusServiceUnavailable, Body: `{"message":"service unavailable"}`},
	)
	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if e := gatewaytest.Error(t, err, zibal.Name, gopay.OpPurchase); e.Code != "102" || e.Message != "merchantیافت نشد." {
		t.Errorf("error = %#v", e)
	}

	_, err = g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})
	if e := gatewaytest.Error(t, err, zibal.Name, gopay.OpPurchase); e.Code != "503" || e.Message != "service unavailable" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: zibal.Name, ID: "1234567", OrderID: "42", Amount: gopay.Tomans(1500)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, zibal.Config{})
	server.JSON(verifyURL, http.StatusOK, `{"result":100,"refNumber":555,"cardNumber":"603799******7890","amount":15000,
		"orderId":"42","paidAt":"2026-12-20T10:00:00.000000","status":1}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"success": {"1"}, "trackId": {"1234567"}, "status": {"2"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "555" || receipt.Card != "603799******7890" || receipt.Details["paidAt"] != "2026-12-20T10:00:00.000000" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"merchant": "M1", "trackId": float64(1234567)}) {
		t.Errorf("request = %v", body)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
		code   string
	}{
		"canceled":         {params: url.Values{"success": {"0"}, "status": {"3"}}, want: gopay.ErrNotPaid, code: "3"},
		"of another":       {params: url.Values{"trackId": {"9"}}, want: gopay.ErrMismatch},
		"verified before":  {answer: `{"result":201,"refNumber":555,"amount":15000}`, want: gopay.ErrAlreadyVerified, code: "201"},
		"not paid":         {answer: `{"result":202}`, want: gopay.ErrNotPaid, code: "202"},
		"of another price": {answer: `{"result":100,"refNumber":555,"amount":9000}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, zibal.Config{})
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}

			receipt, err := g.Verify(context.Background(), tx, test.params)

			e := gatewaytest.Error(t, err, zibal.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "555") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"-1": gopay.StatusPending, "1": gopay.StatusSettled, "2": gopay.StatusPaid, "3": gopay.StatusFailed,
		"12": gopay.StatusFailed, "15": gopay.StatusRefunded, "18": gopay.StatusRefunded, "99": gopay.StatusUnknown,
	} {
		g, server := newGateway(t, zibal.Config{})
		server.JSON(inquiryURL, http.StatusOK, `{"result":100,"status":`+status+`,"amount":15000}`)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want || inquiry.Details["status"] != status {
			t.Errorf("inquiry of the status %s = %+v, want %s", status, inquiry, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(zibal.Gateway).Name(); got != zibal.Name {
		t.Errorf("Name() = %q, want %q", got, zibal.Name)
	}
}

var (
	_ gopay.Gateway  = (*zibal.Gateway)(nil)
	_ gopay.Inquirer = (*zibal.Gateway)(nil)
)
