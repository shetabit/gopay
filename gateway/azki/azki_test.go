package azki_test

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/azki"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	purchaseURL = "POST api.azkivam.com/payment/purchase"
	statusURL   = "POST api.azkivam.com/payment/status"
	verifyURL   = "POST api.azkivam.com/payment/verify"
	key         = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
)

var now = time.Unix(1766300000, 0)

func newGateway(t *testing.T) (*azki.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := azki.New(azki.Config{MerchantID: "M1", Key: key, CallbackURL: "https://shop.test/back", HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	azki.SetNow(g, func() time.Time { return now })
	return g, server
}

func TestNew(t *testing.T) {
	for name, cfg := range map[string]azki.Config{
		"no merchant":       {Key: key},
		"no key":            {MerchantID: "M1"},
		"a key not of hex":  {MerchantID: "M1", Key: "secret"},
		"a key of 16 bytes": {MerchantID: "M1", Key: key[:32]},
	} {
		if _, err := azki.New(cfg); err == nil {
			t.Errorf("New with %s: no error", name)
		}
	}
}

// signature decrypts the signature, as Azki does.
func signature(t *testing.T, header string) string {
	t.Helper()
	sealed, err := hex.DecodeString(header)
	if err != nil {
		t.Fatal(err)
	}
	secret, _ := hex.DecodeString(key)
	block, _ := aes.NewCipher(secret)
	plain := make([]byte, len(sealed))
	cipher.NewCBCDecrypter(block, make([]byte, aes.BlockSize)).CryptBlocks(plain, sealed)
	return string(plain[:len(plain)-int(plain[len(plain)-1])])
}

var invoice = gopay.Invoice{
	Amount: gopay.Tomans(3000), OrderID: "42", Payer: gopay.Payer{Mobile: "9121234567"},
	Items: []gopay.Item{{Name: "a book", Quantity: 2, Price: gopay.Tomans(1000), URL: "https://shop.test/book"}, {Name: "a pen", Price: gopay.Tomans(1000)}},
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchaseURL, http.StatusOK, `{"rsCode":0,"result":{"ticket_id":"ticket-1","payment_uri":"https://azkivam.com/pay/ticket-1"}}`)

	checkout, err := g.Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: azki.Name, ID: "ticket-1", OrderID: "42", Amount: invoice.Amount}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://azkivam.com/pay/ticket-1", Fields: map[string]string{"ticketId": "ticket-1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	request := server.Request(0)
	wantBody := map[string]any{
		"amount": float64(30000), "redirect_uri": "https://shop.test/back", "fallback_uri": "https://shop.test/back",
		"provider_id": "42", "mobile_number": "09121234567", "merchant_id": "M1", "description": "payment using azki",
		"items": []any{
			map[string]any{"name": "a book", "count": float64(2), "amount": float64(10000), "url": "https://shop.test/book"},
			map[string]any{"name": "a pen", "count": float64(1), "amount": float64(10000), "url": ""},
		},
	}
	if body := request.JSON(t); !reflect.DeepEqual(body, wantBody) {
		t.Errorf("request = %v\nwant %v", body, wantBody)
	}
	if request.Header.Get("MerchantId") != "M1" {
		t.Errorf("MerchantId = %q", request.Header.Get("MerchantId"))
	}
	if got := signature(t, request.Header.Get("Signature")); got != "/payment/purchase#1766300000#POST#"+key {
		t.Errorf("signature = %s", got)
	}
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(purchaseURL, http.StatusOK, `{"rsCode":51}`)

	_, err := g.Purchase(context.Background(), invoice)

	if e := gatewaytest.Error(t, err, azki.Name, gopay.OpPurchase); e.Code != "51" || e.Message != "Request data is not valid" {
		t.Errorf("error = %#v", e)
	}
	for name, inv := range map[string]gopay.Invoice{
		"without a mobile": {Amount: invoice.Amount, Items: invoice.Items},
		"without items":    {Amount: invoice.Amount, Payer: invoice.Payer},
	} {
		if _, err := g.Purchase(context.Background(), inv); !errors.Is(err, gopay.ErrMissingData) {
			t.Errorf("purchase %s: error %v, want ErrMissingData", name, err)
		}
	}
}

var tx = gopay.Transaction{Gateway: azki.Name, ID: "ticket-1", OrderID: "42", Amount: invoice.Amount}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(statusURL, http.StatusOK, `{"rsCode":0,"result":{"status":8}}`)
	server.JSON(verifyURL, http.StatusOK, `{"rsCode":0,"result":{}}`)

	receipt, err := g.Verify(context.Background(), tx, nil)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "ticket-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	for i, path := range []string{"/payment/status", "/payment/verify"} {
		request := server.Request(i)
		if body := request.JSON(t); !reflect.DeepEqual(body, map[string]any{"ticket_id": "ticket-1"}) {
			t.Errorf("%s = %v", path, body)
		}
		if got := signature(t, request.Header.Get("Signature")); !strings.HasPrefix(got, path+"#") {
			t.Errorf("the signature of %s = %s", path, got)
		}
	}
}

func TestVerifyFails(t *testing.T) {
	for status, want := range map[string]error{
		"1": gopay.ErrPending, "3": gopay.ErrNotPaid, "4": gopay.ErrNotPaid, "5": gopay.ErrNotPaid, "7": gopay.ErrNotPaid,
		"2": gopay.ErrAlreadyVerified, "6": gopay.ErrAlreadyVerified, "9": gopay.ErrAlreadyVerified,
	} {
		g, server := newGateway(t)
		server.JSON(statusURL, http.StatusOK, `{"rsCode":0,"result":{"status":`+status+`}}`)

		receipt, err := g.Verify(context.Background(), tx, nil)

		e := gatewaytest.Error(t, err, azki.Name, gopay.OpVerify)
		if !errors.Is(err, want) || e.Code != status {
			t.Errorf("status %s: error = %#v, want %v", status, e, want)
		}
		if (want == gopay.ErrAlreadyVerified) != (receipt != nil) {
			t.Errorf("status %s: receipt = %+v", status, receipt)
		}
	}
}

func TestInquire(t *testing.T) {
	for status, want := range map[string]gopay.Status{
		"1": gopay.StatusPending, "8": gopay.StatusPaid, "2": gopay.StatusVerified, "9": gopay.StatusVerified,
		"6": gopay.StatusSettled, "3": gopay.StatusRefunded, "4": gopay.StatusFailed, "5": gopay.StatusCanceled, "7": gopay.StatusFailed,
	} {
		g, server := newGateway(t)
		server.JSON(statusURL, http.StatusOK, `{"rsCode":0,"result":{"status":`+status+`}}`)

		inquiry, err := g.Inquire(context.Background(), tx)
		if err != nil {
			t.Fatal(err)
		}

		if inquiry.Status != want {
			t.Errorf("status %s: %v, want %v", status, inquiry.Status, want)
		}
	}
}

func TestName(t *testing.T) {
	if got := new(azki.Gateway).Name(); got != azki.Name {
		t.Errorf("Name() = %q, want %q", got, azki.Name)
	}
}

var (
	_ gopay.Gateway  = (*azki.Gateway)(nil)
	_ gopay.Inquirer = (*azki.Gateway)(nil)
)
