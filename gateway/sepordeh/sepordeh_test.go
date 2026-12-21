package sepordeh_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/sepordeh"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	addURL    = "POST sepordeh.com/merchant/invoices/add"
	verifyURL = "POST sepordeh.com/merchant/invoices/verify"
)

func newGateway(t *testing.T, direct bool) (*sepordeh.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := sepordeh.New(sepordeh.Config{MerchantID: "M1", CallbackURL: "https://shop.test/back", Direct: direct, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheMerchant(t *testing.T) {
	if _, err := sepordeh.New(sepordeh.Config{}); err == nil {
		t.Error("New without a merchant: no error")
	}
}

func TestPurchase(t *testing.T) {
	for direct, want := range map[bool]string{
		false: "https://sepordeh.com/merchant/invoices/pay/id:Invoice-1",
		true:  "https://sepordeh.com/merchant/invoices/pay/automatic:true/id:Invoice-1",
	} {
		g, server := newGateway(t, direct)
		server.JSON(addURL, http.StatusOK, `{"status":200,"information":{"invoice_id":"Invoice-1"}}`)

		checkout, err := g.Purchase(context.Background(), gopay.Invoice{
			Amount: gopay.Tomans(1000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
		})
		if err != nil {
			t.Fatal(err)
		}

		wantTx := gopay.Transaction{Gateway: sepordeh.Name, ID: "Invoice-1", OrderID: "42", Amount: gopay.Tomans(1000)}
		if checkout.Transaction != wantTx {
			t.Errorf("transaction = %+v, want %+v", checkout.Transaction, wantTx)
		}
		if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != want {
			t.Errorf("redirect = %+v, want %s", r, want)
		}
		wantForm := url.Values{"merchant": {"M1"}, "amount": {"1000"}, "phone": {"09121234567"}, "orderId": {"42"},
			"callback": {"https://shop.test/back"}, "description": {"payment using sepordeh"}}
		if form := server.Request(0).Form(t); !reflect.DeepEqual(form, wantForm) {
			t.Errorf("request = %v, want %v", form, wantForm)
		}
	}
}

func TestPurchaseFails(t *testing.T) {
	for answer, want := range map[string]string{
		`{"status":401,"message":"the merchant is not valid"}`: "the merchant is not valid",
		`{"status":503}`: "سرور درگاه پرداخت در حال حاضر قادر به پاسخگویی نمی باشد",
	} {
		g, server := newGateway(t, false)
		server.JSON(addURL, http.StatusOK, answer)

		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

		if e := gatewaytest.Error(t, err, sepordeh.Name, gopay.OpPurchase); e.Message != want {
			t.Errorf("error = %#v, want the message %s", e, want)
		}
	}
}

var tx = gopay.Transaction{Gateway: sepordeh.Name, ID: "Invoice-1", OrderID: "42", Amount: gopay.Tomans(1000)}

func TestVerify(t *testing.T) {
	g, server := newGateway(t, false)
	server.JSON(verifyURL, http.StatusOK, `{"status":200,"information":{"invoice_id":"Invoice-1","card":"6037****1234","amount":1000}}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"authority": {"Invoice-1"}, "orderId": {"42"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "Invoice-1" || receipt.Card != "6037****1234" || receipt.Details["orderId"] != "42" {
		t.Errorf("receipt = %+v", receipt)
	}
	if form := server.Request(0).Form(t); !reflect.DeepEqual(form, url.Values{"merchant": {"M1"}, "authority": {"Invoice-1"}}) {
		t.Errorf("verification = %v", form)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		answer string
		want   error
		code   string
	}{
		"of another":        {params: url.Values{"authority": {"Invoice-2"}}, want: gopay.ErrMismatch},
		"of another order":  {params: url.Values{"orderId": {"43"}}, want: gopay.ErrMismatch},
		"refused":           {answer: `{"status":404,"message":"the invoice was not found"}`, code: "404"},
		"of another amount": {answer: `{"status":200,"information":{"invoice_id":"Invoice-1","amount":900}}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, false)
			if test.answer != "" {
				server.JSON(verifyURL, http.StatusOK, test.answer)
			}

			_, err := g.Verify(context.Background(), tx, test.params)

			e := gatewaytest.Error(t, err, sepordeh.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(sepordeh.Gateway).Name(); got != sepordeh.Name {
		t.Errorf("Name() = %q, want %q", got, sepordeh.Name)
	}
}

var _ gopay.Gateway = (*sepordeh.Gateway)(nil)
