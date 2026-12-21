package jibit_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/jibit"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokensURL    = "POST napi.jibit.ir/ppg/v3/tokens"
	purchasesURL = "POST napi.jibit.ir/ppg/v3/purchases"
	verifyURL    = "GET napi.jibit.ir/ppg/v3/purchases/77/verify"
	orderURL     = "GET napi.jibit.ir/ppg/v3/purchases"
)

func newGateway(t *testing.T) (*jibit.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	server.JSON(tokensURL, http.StatusOK, `{"accessToken":"AT1","refreshToken":"RT1"}`)
	g, err := jibit.New(jibit.Config{APIKey: "K1", SecretKey: "S1", CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	return g, server
}

func TestNewNeedsTheKeys(t *testing.T) {
	if _, err := jibit.New(jibit.Config{APIKey: "K1"}); err == nil {
		t.Error("New without a secret key: no error")
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchasesURL, http.StatusOK, `{"purchaseId":77,"clientReferenceNumber":"42",
		"pspSwitchingUrl":"https://napi.jibit.ir/ppg/v3/purchases/77/_psp"}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), OrderID: "42",
		Payer:   gopay.Payer{ID: "U7", Mobile: "9121234567", NationalCode: "0012345678", Cards: []string{"6037991234567890"}},
		Options: []gopay.Option{jibit.Wage(gopay.Tomans(100)), jibit.CheckPayerMobile{}},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: jibit.Name, ID: "77", OrderID: "42", Amount: gopay.Tomans(1500)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	if r := checkout.Redirect; r.Method != http.MethodGet || r.URL != "https://napi.jibit.ir/ppg/v3/purchases/77/_psp" {
		t.Errorf("redirect = %+v", r)
	}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, map[string]any{"apiKey": "K1", "secretKey": "S1"}) {
		t.Errorf("token request = %v", body)
	}
	request := server.Request(1)
	wantBody := map[string]any{
		"amount": float64(15000), "currency": "IRR", "callbackUrl": "https://shop.test/back", "clientReferenceNumber": "42",
		"userIdentifier": "U7", "description": "payment using jibit", "payerMobileNumber": "09121234567",
		"payerNationalCode": "0012345678", "payerCardNumber": "6037991234567890", "wage": float64(1000),
		"checkPayerMobileNumber": true,
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) || request.Header.Get("Authorization") != "Bearer AT1" {
		t.Errorf("request = %v with %q\nwant %v", body, request.Header.Get("Authorization"), wantBody)
	}
}

func TestPurchaseWithCards(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchasesURL, http.StatusOK, `{"purchaseId":77,"pspSwitchingUrl":"https://napi.jibit.ir/ppg/v3/purchases/77/_psp"}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{
		Amount: gopay.Tomans(1500), Payer: gopay.Payer{Mobile: "09121234567", Cards: []string{"6037991234567890", "6219861234567890"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	body := server.Request(1).JSON(t)
	if !reflect.DeepEqual(body["payerCardNumbers"], []any{"6037991234567890", "6219861234567890"}) || body["userIdentifier"] != "09121234567" {
		t.Errorf("request = %v", body)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchasesURL, http.StatusBadRequest, `{"errors":[{"code":"amount.is_required","message":"the amount is required"}]}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)})

	if e := gatewaytest.Error(t, err, jibit.Name, gopay.OpPurchase); e.Code != "amount.is_required" || e.Message != "the amount is required" {
		t.Errorf("error = %#v", e)
	}
}

func TestAnExpiredTokenIsRenewed(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(purchasesURL,
		gatewaytest.Answer{Status: http.StatusUnauthorized, Body: `{"errors":[{"code":"security.auth_required"}]}`},
		gatewaytest.Answer{Status: http.StatusOK, Body: `{"purchaseId":77,"pspSwitchingUrl":"https://napi.jibit.ir/psp"}`},
	)

	if _, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1500)}); err != nil {
		t.Fatal(err)
	}

	if paths := []string{server.Request(0).Path, server.Request(2).Path}; paths[0] != "/ppg/v3/tokens" || paths[1] != "/ppg/v3/tokens" {
		t.Errorf("requests = %v, want a new token after the refusal", paths)
	}
}

var tx = gopay.Transaction{Gateway: jibit.Name, ID: "77", OrderID: "42", Amount: gopay.Tomans(1500)}

const order = `{"elements":[{"purchaseId":76,"amount":900},{"purchaseId":77,"amount":15000,
	"pspMaskedCardNumber":"603799******7890","pspRrn":"R1","state":"SUCCESS"}]}`

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(verifyURL, http.StatusOK, `{"status":"SUCCESSFUL"}`)
	server.JSON(orderURL, http.StatusOK, order)

	receipt, err := g.Verify(context.Background(), tx, url.Values{"purchaseId": {"77"}, "status": {"SUCCESSFUL"}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "77" || receipt.Card != "603799******7890" || receipt.Details["pspRrn"] != "R1" {
		t.Errorf("receipt = %+v", receipt)
	}
	if q := server.Request(2).Query(); q.Get("purchaseId") != "77" {
		t.Errorf("query = %v", q)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		verify string
		order  string
		want   error
	}{
		"of another":        {params: url.Values{"purchaseId": {"78"}}, want: gopay.ErrMismatch},
		"failed":            {verify: `{"status":"FAILED"}`, want: gopay.ErrNotPaid},
		"verified before":   {verify: `{"status":"ALREADY_VERIFIED"}`, order: order, want: gopay.ErrAlreadyVerified},
		"of another amount": {verify: `{"status":"SUCCESSFUL"}`, order: `{"elements":[{"purchaseId":77,"amount":900}]}`, want: gopay.ErrMismatch},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.verify != "" {
				server.JSON(verifyURL, http.StatusOK, test.verify)
			}
			if test.order != "" {
				server.JSON(orderURL, http.StatusOK, test.order)
			}

			receipt, err := g.Verify(context.Background(), tx, test.params)

			gatewaytest.Error(t, err, jibit.Name, gopay.OpVerify)
			if !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
			if test.want == gopay.ErrAlreadyVerified && (receipt == nil || receipt.Card != "603799******7890") {
				t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(jibit.Gateway).Name(); got != jibit.Name {
		t.Errorf("Name() = %q, want %q", got, jibit.Name)
	}
}

var _ gopay.Gateway = (*jibit.Gateway)(nil)
