package behpardakht_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/behpardakht"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const pgwURL = "POST bpm.shaparak.ir/pgwchannel/services/pgw"

func envelope(operation, result string) gatewaytest.Answer {
	return gatewaytest.Answer{Status: http.StatusOK, ContentType: "text/xml", Body: `<S:Envelope xmlns:S="http://schemas.xmlsoap.org/soap/envelope/"><S:Body>` +
		`<ns2:` + operation + `Response xmlns:ns2="http://interfaces.core.sw.bps.com/"><return>` + result + `</return></ns2:` + operation + `Response>` +
		`</S:Body></S:Envelope>`}
}

func newGateway(t *testing.T) (*behpardakht.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := behpardakht.New(behpardakht.Config{
		TerminalID: "T1", Username: "U1", Password: "P1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	behpardakht.SetNow(g, func() time.Time { return time.Date(2026, 12, 20, 6, 4, 5, 0, time.UTC) })
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := behpardakht.New(behpardakht.Config{TerminalID: "T1"}); err == nil {
		t.Error("New without a username and a password: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(pgwURL, envelope("bpPayRequest", "0,AF82041a2Bf6989c7fF9"))

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42", Payer: gopay.Payer{ID: "7", Mobile: "09121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: behpardakht.Name, ID: "AF82041a2Bf6989c7fF9", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://bpm.shaparak.ir/pgwchannel/startpay.mellat",
		Fields: map[string]string{"RefId": "AF82041a2Bf6989c7fF9", "MobileNo": "989121234567"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	want1 := `<ns:bpPayRequest xmlns:ns="http://interfaces.core.sw.bps.com/"><terminalId>T1</terminalId><userName>U1</userName>` +
		`<userPassword>P1</userPassword><orderId>42</orderId><amount>10000</amount><localDate>20261220</localDate>` +
		`<localTime>093405</localTime><additionalData>payment using behpardakht</additionalData>` +
		`<callBackUrl>https://shop.test/back</callBackUrl><payerId>7</payerId></ns:bpPayRequest>`
	if body := string(server.Request(0).Body); !strings.Contains(body, want1) {
		t.Errorf("the request lacks %s:\n%s", want1, body)
	}
}

func TestPurchaseWithShares(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(pgwURL, envelope("bpCumulativeDynamicPayRequest", "0,R1"))

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1000), OrderID: "42",
		Options: []gopay.Option{behpardakht.Shares{
			{IBAN: "IR010000000000000000000001", Amount: gopay.Tomans(600), PayID: "11"},
			{IBAN: "IR020000000000000000000002", Amount: gopay.Tomans(400)},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := `<additionalData>IR010000000000000000000001,6000,11;IR020000000000000000000002,4000,0;</additionalData>`
	if body := string(server.Request(0).Body); !strings.Contains(body, want) || !strings.Contains(body, "<ns:bpCumulativeDynamicPayRequest") {
		t.Errorf("the request lacks %s:\n%s", want, body)
	}

	_, err = g.Purchase(context.Background(), gopay.Invoice{
		Amount:  gopay.Tomans(1000),
		Options: []gopay.Option{behpardakht.Shares{{IBAN: "IR010000000000000000000001", Amount: gopay.Tomans(600)}}},
	})
	if !errors.Is(err, gopay.ErrInvalidAmount) {
		t.Errorf("shares of another total: error %v, want ErrInvalidAmount", err)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(pgwURL, envelope("bpPayRequest", "21"))

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, behpardakht.Name, gopay.OpPurchase); e.Code != "21" || e.Message != "پذیرنده نامعتبر است" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: behpardakht.Name, ID: "R1", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"RefId": {"R1"}, "ResCode": {"0"}, "SaleOrderId": {"42"}, "SaleReferenceId": {"555"},
		"CardHolderPan": {"6037****1234"}, "CardHolderInfo": {"H1"}, "FinalAmount": {"10000"}}
)

func operations(server *gatewaytest.Server) []string {
	var names []string
	for _, r := range server.Requests() {
		body := string(r.Body)
		start := strings.Index(body, "<ns:") + len("<ns:")
		names = append(names, body[start:start+strings.IndexAny(body[start:], " >")])
	}
	return names
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(pgwURL, envelope("bpVerifyRequest", "0"), envelope("bpSettleRequest", "0"))

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "555" || receipt.Card != "6037****1234" || receipt.Details["CardHolderInfo"] != "H1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if ops := operations(server); !reflect.DeepEqual(ops, []string{"bpVerifyRequest", "bpSettleRequest"}) {
		t.Errorf("operations = %v", ops)
	}
	want := `<terminalId>T1</terminalId><userName>U1</userName><userPassword>P1</userPassword>` +
		`<orderId>42</orderId><saleOrderId>42</saleOrderId><saleReferenceId>555</saleReferenceId>`
	if body := string(server.Request(1).Body); !strings.Contains(body, want) {
		t.Errorf("the request lacks %s:\n%s", want, body)
	}
}

func TestVerifyFinishesAPaymentVerifiedBefore(t *testing.T) {
	for settle, ops := range map[string][]string{"0": {"bpVerifyRequest", "bpSettleRequest"}, "45": {"bpVerifyRequest", "bpSettleRequest"}} {
		g, server := newGateway(t)
		server.Sequence(pgwURL, envelope("bpVerifyRequest", "43"), envelope("bpSettleRequest", settle))

		receipt, err := g.Verify(context.Background(), tx, callback)

		if !errors.Is(err, gopay.ErrAlreadyVerified) || receipt == nil || receipt.ReferenceID != "555" {
			t.Errorf("verify again with the settlement %s = %+v, %v; want the receipt and ErrAlreadyVerified", settle, receipt, err)
		}
		if got := operations(server); !reflect.DeepEqual(got, ops) {
			t.Errorf("operations = %v, want %v", got, ops)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		answers []gatewaytest.Answer
		want    error
		code    string
		ops     []string
	}{
		"canceled":         {params: url.Values{"RefId": {"R1"}, "ResCode": {"17"}}, want: gopay.ErrNotPaid, code: "17"},
		"of another":       {params: url.Values{"RefId": {"R9"}, "ResCode": {"0"}, "SaleOrderId": {"42"}, "SaleReferenceId": {"555"}}, want: gopay.ErrMismatch},
		"of another order": {params: url.Values{"RefId": {"R1"}, "ResCode": {"0"}, "SaleOrderId": {"43"}, "SaleReferenceId": {"555"}}, want: gopay.ErrMismatch},
		"no reference":     {params: url.Values{"RefId": {"R1"}, "ResCode": {"0"}, "SaleOrderId": {"42"}}, want: gopay.ErrMissingData},
		"not verified": {
			answers: []gatewaytest.Answer{envelope("bpVerifyRequest", "44"), envelope("bpReversalRequest", "0")},
			code:    "44", ops: []string{"bpVerifyRequest", "bpReversalRequest"},
		},
		"not settled": {
			answers: []gatewaytest.Answer{envelope("bpVerifyRequest", "0"), envelope("bpSettleRequest", "34"), envelope("bpReversalRequest", "0")},
			code:    "34", ops: []string{"bpVerifyRequest", "bpSettleRequest", "bpReversalRequest"},
		},
		"reversed": {
			answers: []gatewaytest.Answer{envelope("bpVerifyRequest", "0"), envelope("bpSettleRequest", "48")},
			want:    gopay.ErrNotPaid, code: "48", ops: []string{"bpVerifyRequest", "bpSettleRequest"},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answers != nil {
				server.Sequence(pgwURL, test.answers...)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, behpardakht.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
			if got := operations(server); !reflect.DeepEqual(got, test.ops) {
				t.Errorf("operations = %v, want %v", got, test.ops)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(behpardakht.Gateway).Name(); got != behpardakht.Name {
		t.Errorf("Name() = %q, want %q", got, behpardakht.Name)
	}
}

var _ gopay.Gateway = (*behpardakht.Gateway)(nil)
