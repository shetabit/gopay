package irankish_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/irankish"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	tokenURL   = "POST ikc.shaparak.ir/api/v3/tokenization/make"
	confirmURL = "POST ikc.shaparak.ir/api/v3/confirmation/purchase"
)

var key = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func publicKey(t *testing.T, typ string) string {
	t.Helper()
	der := x509.MarshalPKCS1PublicKey(&key().PublicKey)
	if typ == "PUBLIC KEY" {
		var err error
		if der, err = x509.MarshalPKIXPublicKey(&key().PublicKey); err != nil {
			t.Fatal(err)
		}
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}))
}

var now = time.Date(2026, 12, 20, 6, 4, 5, 0, time.UTC)

func newGateway(t *testing.T) (*irankish.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	g, err := irankish.New(irankish.Config{
		TerminalID: "08000001", Password: "1234567890ABCDEF", AcceptorID: "A1", PublicKey: publicKey(t, "PUBLIC KEY"),
		CallbackURL: "https://shop.test/back", HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	irankish.SetNow(g, func() time.Time { return now })
	return g, server
}

func TestNew(t *testing.T) {
	valid := irankish.Config{TerminalID: "08000001", Password: "1234567890ABCDEF", AcceptorID: "A1", PublicKey: publicKey(t, "RSA PUBLIC KEY")}
	if _, err := irankish.New(valid); err != nil {
		t.Errorf("New with a PKCS #1 key: %v", err)
	}
	for name, change := range map[string]func(*irankish.Config){
		"no acceptor":         func(c *irankish.Config) { c.AcceptorID = "" },
		"a password not hex":  func(c *irankish.Config) { c.Password = "secret" },
		"a key not in PEM":    func(c *irankish.Config) { c.PublicKey = "MIIBIjAN" },
		"a key of other kind": func(c *irankish.Config) { c.PublicKey = "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n" },
	} {
		cfg := valid
		change(&cfg)
		if _, err := irankish.New(cfg); err == nil {
			t.Errorf("New with %s: no error", name)
		}
	}
}

// checkEnvelope checks that the envelope proves the plain data with the
// key it carries, as Irankish checks it.
func checkEnvelope(t *testing.T, envelope map[string]any, plain string) {
	t.Helper()
	data, err := hex.DecodeString(envelope["data"].(string))
	if err != nil {
		t.Fatal(err)
	}
	iv, err := hex.DecodeString(envelope["iv"].(string))
	if err != nil || len(iv) != aes.BlockSize {
		t.Fatalf("iv = %x, %v", iv, err)
	}
	//lint:ignore SA1019 the envelope is PKCS #1 v1.5, as Irankish takes it.
	secret, err := rsa.DecryptPKCS1v15(nil, key(), data)
	if err != nil || len(secret) != 16+sha256.Size {
		t.Fatalf("the envelope has %x, %v", secret, err)
	}
	block, err := aes.NewCipher(secret[:16])
	if err != nil {
		t.Fatal(err)
	}
	want, _ := hex.DecodeString(plain)
	n := aes.BlockSize - len(want)%aes.BlockSize
	want = append(want, bytes.Repeat([]byte{byte(n)}, n)...)
	sealed := make([]byte, len(want))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(sealed, want)
	if sum := sha256.Sum256(sealed); !bytes.Equal(sum[:], secret[16:]) {
		t.Errorf("the envelope does not prove %s", plain)
	}
}

func TestPurchase(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"responseCode":"00","description":"ok","status":true,"result":{"token":"token-1"}}`)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000), OrderID: "42"})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: irankish.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodPost, URL: "https://ikc.shaparak.ir/iuiv3/IPG/Index/", Fields: map[string]string{"tokenIdentity": "token-1"}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v, want %+v", checkout.Redirect, wantRedirect)
	}
	body := server.Request(0).JSON(t)
	request := body["request"].(map[string]any)
	if id, _ := request["requestId"].(string); id == "" {
		t.Errorf("the request has no id: %v", request)
	}
	delete(request, "requestId")
	wantRequest := map[string]any{
		"acceptorId": "A1", "amount": float64(10000), "billInfo": nil, "paymentId": nil, "requestTimestamp": float64(now.Unix()),
		"revertUri": "https://shop.test/back", "terminalId": "08000001", "transactionType": "Purchase",
	}
	if !reflect.DeepEqual(request, wantRequest) {
		t.Errorf("request = %v\nwant %v", request, wantRequest)
	}
	checkEnvelope(t, body["authenticationEnvelope"].(map[string]any), "080000011234567890ABCDEF00000001000000")
}

func TestPurchaseFails(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(tokenURL, http.StatusOK, `{"responseCode":"916","description":"the acceptor is not valid","status":false}`)

	_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: gopay.Tomans(1000)})

	if e := gatewaytest.Error(t, err, irankish.Name, gopay.OpPurchase); e.Code != "916" || e.Message != "شماره پذیرنده نا معتبر می باشد (Tokenization)" {
		t.Errorf("error = %#v", e)
	}
}

var (
	tx       = gopay.Transaction{Gateway: irankish.Name, ID: "token-1", OrderID: "42", Amount: gopay.Tomans(1000)}
	callback = url.Values{"token": {"token-1"}, "responseCode": {"00"}, "retrievalReferenceNumber": {"rrn-1"},
		"systemTraceAuditNumber": {"trace-1"}, "amount": {"10000"}, "maskedPan": {"603799******1234"}}
)

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(confirmURL, http.StatusOK, `{"responseCode":"00","description":"ok","status":true,"result":{"responseCode":"00"}}`)

	receipt, err := g.Verify(context.Background(), tx, callback)
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != "rrn-1" || receipt.Card != "603799******1234" || receipt.Details["systemTraceAuditNumber"] != "trace-1" {
		t.Errorf("receipt = %+v", receipt)
	}
	want := map[string]any{"terminalId": "08000001", "retrievalReferenceNumber": "rrn-1", "systemTraceAuditNumber": "trace-1", "tokenIdentity": "token-1"}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, want) {
		t.Errorf("confirmation = %v, want %v", body, want)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params  url.Values
		answer  string
		want    error
		code    string
		message string
	}{
		"canceled":          {params: url.Values{"token": {"token-1"}, "responseCode": {"17"}}, want: gopay.ErrNotPaid, code: "17", message: "از انجام تراکنش صرف نظر شد"},
		"abandoned":         {params: url.Values{"token": {"token-1"}, "responseCode": {"05"}}, want: gopay.ErrNotPaid, code: "05", message: "از انجام تراکنش صرف نظر شد"},
		"of another":        {params: url.Values{"token": {"token-2"}, "responseCode": {"00"}}, want: gopay.ErrMismatch},
		"of another amount": {params: url.Values{"token": {"token-1"}, "responseCode": {"00"}, "retrievalReferenceNumber": {"rrn-1"}, "amount": {"9000"}}, want: gopay.ErrMismatch},
		"no reference":      {params: url.Values{"token": {"token-1"}, "responseCode": {"00"}}, want: gopay.ErrMissingData},
		"refused":           {answer: `{"responseCode":"25","description":"not found","status":false}`, code: "25", message: "تراکنش اصلی یافت نشد"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t)
			if test.answer != "" {
				server.JSON(confirmURL, http.StatusOK, test.answer)
			}
			params := test.params
			if params == nil {
				params = callback
			}

			_, err := g.Verify(context.Background(), tx, params)

			e := gatewaytest.Error(t, err, irankish.Name, gopay.OpVerify)
			if test.want != nil && !errors.Is(err, test.want) || e.Code != test.code || test.message != "" && e.Message != test.message {
				t.Errorf("error = %#v, want %v with the code %q", e, test.want, test.code)
			}
		})
	}
}

func TestName(t *testing.T) {
	if got := new(irankish.Gateway).Name(); got != irankish.Name {
		t.Errorf("Name() = %q, want %q", got, irankish.Name)
	}
}

var _ gopay.Gateway = (*irankish.Gateway)(nil)
