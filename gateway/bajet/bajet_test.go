package bajet_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/bajet"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	api        = "POST jetpay.mybajet.ir/api/v1/jetpay/"
	tokenURL   = api + "token"
	orderURL   = api + "order"
	inquiryURL = api + "inquiry"
	verifyURL  = api + "verify"
)

func newGateway(t *testing.T, cfg bajet.Config) (*bajet.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(tokenURL, http.StatusOK, `{"status":200,"success":true,"result":{"token":"AT1"}}`)
	cfg.Username, cfg.Password, cfg.TerminalID = "U1", "P1", "TR1"
	cfg.HTTPClient = server.Client()
	g, err := bajet.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := bajet.New(bajet.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a terminal: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t, bajet.Config{CallbackURL: "https://shop.test/back"})
	server.JSON(orderURL, http.StatusOK, `{"status":200,"success":true,"result":{"referenceId":"ref-1",
		"referUrl":"https://jetpay.mybajet.ir/pay?ref=ref-1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567", NationalCode: "0012345678"},
		Options: []gopay.Option{bajet.Basket{{Brand: "Acme", ProductType: 3, Count: 2}}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: bajet.Name, ID: "ref-1", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://jetpay.mybajet.ir/pay?ref=ref-1" {
		t.Errorf("redirect = %+v", r)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"username": "U1", "password": "P1", "terminalId": "TR1"}) {
		t.Errorf("token request = %v", body)
	}
	request := server.Request(1)
	wantBody := map[string]any{
		"orderId": "42", "amount": float64(15000), "returnUrl": "https://shop.test/back", "mobile": "09121234567",
		"nationalId": "0012345678", "basketItems": []any{map[string]any{"brand": "Acme", "productType": float64(3), "count": float64(2)}},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer AT1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseInTomans(t *testing.T) {
	g, server := newGateway(t, bajet.Config{AmountsInTomans: true})
	server.JSON(orderURL, http.StatusOK, `{"success":true,"result":{"referenceId":"ref-1","referUrl":"https://jetpay.mybajet.ir/pay"}}`)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)}); err != nil {
		t.Fatal(err)
	}

	body := server.Request(1).JSON(t)
	if _, ok := body["returnUrl"]; body["amount"] != float64(1500) || ok {
		t.Errorf("request = %v, want tomans and the return URL of the terminal", body)
	}
}

func TestPurchaseFails(t *testing.T) {
	tests := map[string]struct {
		status  int
		answer  string
		options []gopay.Option
		code    string
	}{
		"refused":         {status: http.StatusBadRequest, answer: `{"status":400,"success":false,"result":{"error":{"code":1002,"message":"bad amount"}}}`, code: "1002"},
		"to a plain page": {status: http.StatusOK, answer: `{"success":true,"result":{"referenceId":"ref-1","referUrl":"http://evil.test/pay"}}`},
		"of a bad basket": {options: []gopay.Option{bajet.Basket{{Brand: "Acme", ProductType: 3}}}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, bajet.Config{})
			if test.answer != "" {
				server.JSON(orderURL, test.status, test.answer)
			}

			_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500), Options: test.options})

			if e := gatewaytest.Error(t, err, bajet.Name, gopay.OpPurchase); e.Code != test.code {
				t.Errorf("error = %#v, want the code %q", e, test.code)
			}
		})
	}
}

var tx = gopay.Transaction{Gateway: bajet.Name, ID: "ref-1", OrderID: "42", Amount: gopay.Tomans(1500)}

func inquiry(status string) string {
	return `{"success":true,"result":{"referenceId":"ref-1","orderId":"42","amount":15000,"finalStatus":"` + status + `"}}`
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, bajet.Config{})
	server.JSON(inquiryURL, http.StatusOK, inquiry("SUCCESS"))
	server.JSON(verifyURL, http.StatusOK, `{"success":true,"result":{"referenceId":"ref-1","orderId":"42","creditAmount":10000,"cashAmount":5000}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"id": {"ref-1"}, "status": {"true"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "ref-1" || receipt.Details["creditAmount"] != "10000" || receipt.Details["cashAmount"] != "5000" {
		t.Errorf("receipt = %+v", receipt)
	}
	for _, i := range []int{1, 3} {
		if body := server.Request(i).JSON(t); !reflect.DeepEqual(body, map[string]any{"referenceId": "ref-1"}) {
			t.Errorf("request %d = %v", i, body)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		inquiry string
		verify  string
		want    error
	}{
		"of another":         {params: url.Values{"id": {"attacker-ref"}}, want: gopay.ErrMismatch},
		"of another order":   {inquiry: `{"success":true,"result":{"referenceId":"ref-1","orderId":"43","amount":15000,"finalStatus":"SUCCESS"}}`, want: gopay.ErrMismatch},
		"of another amount":  {inquiry: `{"success":true,"result":{"referenceId":"ref-1","orderId":"42","amount":9000,"finalStatus":"SUCCESS"}}`, want: gopay.ErrMismatch},
		"verified before":    {inquiry: inquiry("VERIFIED"), want: gopay.ErrAlreadyVerified},
		"pending":            {inquiry: inquiry("PEND"), want: gopay.ErrPending},
		"failed":             {inquiry: inquiry("FAILED"), want: gopay.ErrNotPaid},
		"paid another share": {inquiry: inquiry("SUCCESS"), verify: `{"success":true,"result":{"referenceId":"ref-1","orderId":"42","creditAmount":10000,"cashAmount":4000}}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, bajet.Config{})
			if test.inquiry != "" {
				server.JSON(inquiryURL, http.StatusOK, test.inquiry)
			}
			if test.verify != "" {
				server.JSON(verifyURL, http.StatusOK, test.verify)
			}

			receipt, err := g.Verify(context.Background(), tx, test.params)

			gatewaytest.Error(t, err, bajet.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "ref-1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"INIT": gopay.StatusPending, "PEND": gopay.StatusPending, "SUCCESS": gopay.StatusPaid, "VERIFIED": gopay.StatusSettled,
		"REVERSE": gopay.StatusRefunded, "REFUND": gopay.StatusRefunded, "FAILED": gopay.StatusFailed, "OTHER": gopay.StatusUnknown,
	} {
		g, server := newGateway(t, bajet.Config{})
		server.JSON(inquiryURL, http.StatusOK, inquiry(status))

		got, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if got.Status != want || got.Details["finalStatus"] != status {
			t.Errorf("inquiry of %s = %+v, want %s", status, got, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(bajet.Gateway).Name(); got != bajet.Name {
		t.Errorf("Name() = %q, want %q", got, bajet.Name)
	}
}

var (
	_ gopay.Gateway  = (*bajet.Gateway)(nil)
	_ gopay.Inquirer = (*bajet.Gateway)(nil)
)
