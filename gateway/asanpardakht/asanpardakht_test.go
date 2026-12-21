package asanpardakht_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/asanpardakht"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	api           = "ipgrest.asanpardakht.ir/v1/"
	timeURL       = "GET " + api + "Time"
	tokenURL      = "POST " + api + "Token"
	tranResultURL = "GET " + api + "TranResult"
	verifyURL     = "POST " + api + "Verify"
	settlementURL = "POST " + api + "Settlement"
)

func newGateway(t *testing.T) (*asanpardakht.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := asanpardakht.New(asanpardakht.Config{
		Username: "U1", Password: "P1", MerchantConfigID: 7, CallbackURL: "https://shop.test/back?cart=1", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheCredentials(t *testing.T) {
	if _, err := asanpardakht.New(asanpardakht.Config{Username: "U1", Password: "P1"}); err == nil {
		t.Error("New without a merchant config id: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(timeURL, http.StatusOK, `"20240101 102030"`)
	server.JSON(tokenURL, http.StatusOK, `"the-token"`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
	})
	if err != nil {
		t.Fatal(err)
	}

	id := checkout.Transaction.ID
	if _, err := strconv.ParseInt(id, 10, 64); err != nil || checkout.Transaction.OrderID != "42" {
		t.Errorf("transaction = %+v, want a numeric id", checkout.Transaction)
	}
	want := gopay.Redirect{Method: http.MethodPost, URL: "https://asan.shaparak.ir", Fields: map[string]string{"RefID": "the-token", "mobileap": "09121234567"}}
	if !reflect.DeepEqual(checkout.Redirect, want) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, want)
	}
	request := server.Request(1)
	n, _ := strconv.ParseFloat(id, 64)
	wantBody := map[string]any{
		"serviceTypeId": float64(1), "merchantConfigurationId": float64(7), "localInvoiceId": n,
		"amountInRials": float64(15000), "localDate": "20240101 102030",
		"callbackURL": "https://shop.test/back?cart=1&invoice=" + id, "paymentId": "0", "additionalData": "",
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
	if request.Header.Get("usr") != "U1" || request.Header.Get("pwd") != "P1" {
		t.Errorf("header = %v", request.Header)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(timeURL, http.StatusOK, `"20240101 102030"`)
	server.JSON(tokenURL, http.StatusUnauthorized, `{"message":"unauthorized"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, asanpardakht.Name, gopay.OpPurchase); e.Code != "401" || e.Message != "unauthorized. probably wrong or unsent header(s)" {
		t.Errorf("error = %#v", e)
	}
}

var tx = gopay.Transaction{Gateway: asanpardakht.Name, ID: "3271625171", OrderID: "42", Amount: gopay.Tomans(1500)}

const tranResult = `{"cardNumber":"603799******1234","rrn":"R1","refID":"the-token","amount":"15000",
	"payGateTranID":987654,"salesOrderID":3271625171}`

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tranResultURL, http.StatusOK, tranResult)
	server.JSON(verifyURL, http.StatusOK, `{}`)
	server.JSON(settlementURL, http.StatusOK, `{}`)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"invoice": {"3271625171"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "987654" || receipt.Card != "603799******1234" || receipt.Details["rrn"] != "R1" || receipt.Details["settlement"] != "done" {
		t.Errorf("receipt = %+v", receipt)
	}
	if q := server.Request(0).Query(); q.Get("merchantConfigurationId") != "7" || q.Get("localInvoiceId") != "3271625171" {
		t.Errorf("query = %v", q)
	}
	want := map[string]any{"merchantConfigurationId": float64(7), "payGateTranId": float64(987654)}
	for _, i := range []int{1, 2} {
		if body := server.Request(i).JSON(t); !reflect.DeepEqual(body, want) {
			t.Errorf("request %d = %v", i, body)
		}
	}
}

func TestVerifyTellsAFailedSettlement(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tranResultURL, http.StatusOK, tranResult)
	server.JSON(verifyURL, http.StatusOK, `{}`)
	server.JSON(settlementURL, 571, `{}`)

	receipt, err := g.Verify(context.Background(), tx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if got := receipt.Details["settlement"]; got != "misconfiguration OR not yet processed (code 571)" {
		t.Errorf("settlement = %q", got)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params     url.Values
		tranResult string
		status     int
		verify     int
		want       error
		code       string
	}{
		"of another":        {params: url.Values{"invoice": {"1"}}, want: gopay.ErrMismatch},
		"not paid":          {status: 472, tranResult: `{}`, want: gopay.ErrNotPaid, code: "472"},
		"of another amount": {status: http.StatusOK, tranResult: `{"payGateTranID":987654,"amount":"9000"}`, want: gopay.ErrMismatch},
		"not verified":      {status: http.StatusOK, tranResult: tranResult, verify: http.StatusBadRequest, code: "400"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.tranResult != "" {
				server.JSON(tranResultURL, test.status, test.tranResult)
			}
			if test.verify != 0 {
				server.JSON(verifyURL, test.verify, `{"message":"already verified"}`)
			}

			_, err := g.Verify(context.Background(), tx, test.params)

			e := gatewaytest.Error(t, err, asanpardakht.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestFollowUps(t *testing.T) {
	verified := tx
	verified.ReferenceID = "987654"
	tests := map[string]func(*asanpardakht.Gateway, gopay.Transaction) (*gopay.Receipt, error){
		"Cancel": func(g *asanpardakht.Gateway, tx gopay.Transaction) (*gopay.Receipt, error) {
			return g.Cancel(context.Background(), tx)
		},
		"Reverse": func(g *asanpardakht.Gateway, tx gopay.Transaction) (*gopay.Receipt, error) {
			return g.Refund(context.Background(), tx)
		},
	}
	for path, f := range tests {
		t.Run(path, func(t *testing.T) {
			g, server := newGateway(t)
			server.JSON("POST "+api+path, http.StatusOK, `{}`)

			receipt, err := f(g, verified)
			if err != nil {
				t.Fatal(err)
			}
			if receipt.ReferenceID != "987654" {
				t.Errorf("receipt = %+v", receipt)
			}
			if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"merchantConfigurationId": float64(7), "payGateTranId": float64(987654)}) {
				t.Errorf("request = %v", body)
			}

			if _, err := f(g, tx); !errors.Is(err, gopay.ErrMissingData) {
				t.Errorf("without the reference: error %v, want ErrMissingData", err)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(asanpardakht.Gateway).Name(); got != asanpardakht.Name {
		t.Errorf("Name() = %q, want %q", got, asanpardakht.Name)
	}
}

var (
	_ gopay.Gateway  = (*asanpardakht.Gateway)(nil)
	_ gopay.Canceler = (*asanpardakht.Gateway)(nil)
	_ gopay.Refunder = (*asanpardakht.Gateway)(nil)
)
