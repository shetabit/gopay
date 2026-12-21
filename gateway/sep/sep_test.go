package sep_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sep"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL   = "POST sep.shaparak.ir/onlinepg/onlinepg"
	verifyURL  = "POST sep.shaparak.ir/verifyTxnRandomSessionkey/ipg/VerifyTransaction"
	reverseURL = "POST sep.shaparak.ir/verifyTxnRandomSessionkey/ipg/ReverseTransaction"
)

func newGateway(t *testing.T) (*sep.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := sep.New(sep.Config{TerminalID: "2015", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheTerminal(t *testing.T) {
	if _, err := sep.New(sep.Config{}); err == nil {
		t.Error("New without a terminal: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"status":1,"token":"token-1"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
		Options: []gopay.Option{sep.ResNums{"a", "", "c"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: sep.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://sep.shaparak.ir/OnlinePG/OnlinePG", Fields: map[string]string{"Token": "token-1", "GetMethod": "false"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	wantBody := map[string]any{
		"action": "token", "TerminalId": "2015", "Amount": float64(10000), "ResNum": "42", "RedirectUrl": "https://shop.test/back",
		"CellNumber": "09121234567", "ResNum1": "a", "ResNum2": "", "ResNum3": "c", "ResNum4": "",
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
}

func TestPurchasePaysOnThePageOfTheAnswer(t *testing.T) {
	for page, want := range map[string]string{
		"https://sep2.shaparak.ir/OnlinePG/OnlinePG": "https://sep2.shaparak.ir/OnlinePG/OnlinePG",
		"http://evil.test/pay":                       "https://sep.shaparak.ir/OnlinePG/OnlinePG",
	} {
		g, server := newGateway(t)
		server.Handle(tokenURL, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-IPG-Url", page)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":1,"token":"token-1"}`))
		})

		checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})
		if err != nil {
			t.Fatal(err)
		}

		if checkout.Redirect.URL != want {
			t.Errorf("url of the page %s = %s, want %s", page, checkout.Redirect.URL, want)
		}
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"status":-1,"errorCode":12,"errorDesc":"description"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, sep.Name, gopay.OpPurchase); e.Code != "12" || e.Message != "شماره ترمینال ارسال شده یافت نشد." {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: sep.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"Status": {"2"}, "RefNum": {"reference-1"}, "Token": {"token-1"}, "ResNum": {"42"}}
)

const detail = `{"AffectiveAmount":10000,"OrginalAmount":10000,"StraceNo":"trace-1","StraceDate":"2024-01-01",
	"RRN":"rrn-1","RefNum":"reference-1","MaskedPan":"6037****1234","TerminalNumber":2015}`

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"ResultCode":0,"Success":true,"TransactionDetail":`+detail+`}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "reference-1" || receipt.Card != "6037****1234" || receipt.Details["RRN"] != "rrn-1" || receipt.Details["StraceNo"] != "trace-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"RefNum": "reference-1", "TerminalNumber": "2015"}) {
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
		"canceled":            {params: url.Values{"Status": {"1"}, "Token": {"token-1"}}, want: gopay.ErrNotPaid, code: "1"},
		"of another":          {params: url.Values{"Status": {"2"}, "Token": {"token-2"}, "RefNum": {"reference-1"}}, want: gopay.ErrMismatch, code: "-108"},
		"without its token":   {params: url.Values{"Status": {"2"}, "RefNum": {"reference-1"}}, want: gopay.ErrMismatch, code: "-108"},
		"without a reference": {params: url.Values{"Status": {"2"}, "Token": {"token-1"}}, want: gopay.ErrMissingData},
		"verified before":     {answer: `{"ResultCode":2,"Success":true,"TransactionDetail":` + detail + `}`, want: gopay.ErrAlreadyVerified, code: "2"},
		"reversed":            {answer: `{"ResultCode":5,"Success":false}`, want: gopay.ErrNotPaid, code: "5"},
		"of another amount":   {answer: `{"ResultCode":0,"Success":true,"TransactionDetail":{"AffectiveAmount":9000,"RefNum":"reference-1"}}`, want: gopay.ErrMismatch, code: "-107"},
		"refused":             {answer: `{"ResultCode":-106,"Success":false}`, code: "-106"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			receipt, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, sep.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.ReferenceID != "reference-1") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestRefund(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(reverseURL, http.StatusOK, `{"ResultCode":0,"Success":true,"TransactionDetail":`+detail+`}`)
	verified := tx
	verified.ReferenceID = "reference-1"

	receipt, err := g.Refund(context.Background(), verified)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "reference-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"RefNum": "reference-1", "TerminalNumber": "2015"}) {
		t.Errorf("request = %v", body)
	}
	if _, err := g.Refund(context.Background(), tx); !errors.Is(err, gopay.ErrMissingData) {
		t.Errorf("refund without the reference: error %v, want ErrMissingData", err)
	}
}

func TestName(t *testing.T) {
	if got := new(sep.Gateway).Name(); got != sep.Name {
		t.Errorf("Name() = %q, want %q", got, sep.Name)
	}
}

var (
	_ gopay.Gateway  = (*sep.Gateway)(nil)
	_ gopay.Refunder = (*sep.Gateway)(nil)
)
