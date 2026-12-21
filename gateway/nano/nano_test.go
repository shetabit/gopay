package nano_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/nano"
	"github.com/shetabit/gopay/internal/gatewaytest"
)

const (
	nodeURL = "POST node.test/rpc"
	hash    = "991CF190094C00F0B68E2E5F75F6BEE95A2E0BD93CEAA4A6734DB9F19B728918"
)

// seen is when the node first saw the send of the tests.
var seen = time.Unix(1763200000, 0)

func newGateway(t *testing.T, change ...func(*nano.Config)) (*nano.Gateway, *gatewaytest.Server) {
	t.Helper()
	server := gatewaytest.NewServer(t)
	claims, err := nano.NewClaimsDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := nano.Config{
		NodeURL: "https://node.test/rpc", PayTo: burn, Claims: claims, PaymentPageURL: "https://shop.test/pay",
		CallbackURL: "https://shop.test/back", ConfirmationDelay: time.Nanosecond, HTTPClient: server.Client(),
	}
	for _, change := range change {
		change(&cfg)
	}
	g, err := nano.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	nano.SetNow(g, func() time.Time { return seen.Add(100 * time.Second) })
	return g, server
}

func TestNewNeedsItsConfig(t *testing.T) {
	claims, err := nano.NewClaimsDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	valid := nano.Config{NodeURL: "https://node.test/rpc", PayTo: burn, Claims: claims, PaymentPageURL: "https://shop.test/pay"}
	for name, change := range map[string]func(*nano.Config){
		"no node":         func(c *nano.Config) { c.NodeURL = "" },
		"no account":      func(c *nano.Config) { c.PayTo = "" },
		"a wrong account": func(c *nano.Config) { c.PayTo = strings.TrimSuffix(burn, "p") + "q" },
		"no claims":       func(c *nano.Config) { c.Claims = nil },
		"no payment page": func(c *nano.Config) { c.PaymentPageURL = "" },
	} {
		cfg := valid
		change(&cfg)
		if _, err := nano.New(cfg); err == nil {
			t.Errorf("New with %s: no error", name)
		}
	}
	if _, err := nano.New(valid); err != nil {
		t.Errorf("New(%+v): %v", valid, err)
	}
}

func TestPurchaseBindsTheInvoiceToItsRepresentative(t *testing.T) {
	g, server := newGateway(t)

	checkout, err := g.Purchase(context.Background(), gopay.Invoice{Amount: price, OrderID: order})
	if err != nil {
		t.Fatal(err)
	}

	want := gopay.Transaction{Gateway: nano.Name, ID: order, OrderID: order, Amount: price}
	if checkout.Transaction != want {
		t.Errorf("transaction = %+v, want %+v", checkout.Transaction, want)
	}
	wantRedirect := gopay.Redirect{Method: http.MethodGet, URL: "https://shop.test/pay", Fields: map[string]string{
		"account": burn, "amount": priceRaw, "representative": representative, "order": order, "callback": "https://shop.test/back",
	}}
	if !reflect.DeepEqual(checkout.Redirect, wantRedirect) {
		t.Errorf("redirect = %+v\nwant %+v", checkout.Redirect, wantRedirect)
	}
	if n := len(server.Requests()); n != 0 {
		t.Errorf("the purchase sent %d requests to the node, want none", n)
	}
}

func TestPurchaseRefusesAnAmountNotInXNO(t *testing.T) {
	g, _ := newGateway(t)
	for _, amount := range []gopay.Money{gopay.Rials(1000), {Currency: gopay.XNO}} {
		_, err := g.Purchase(context.Background(), gopay.Invoice{Amount: amount})

		if gatewaytest.Error(t, err, nano.Name, gopay.OpPurchase); !errors.Is(err, gopay.ErrInvalidAmount) {
			t.Errorf("%v: error = %v, want %v", amount, err, gopay.ErrInvalidAmount)
		}
	}
}

var tx = gopay.Transaction{Gateway: nano.Name, ID: order, OrderID: order, Amount: price}

// block returns the block_info answer of a node for the send of the vector,
// with the fields changed.
func block(changes map[string]any) string {
	b := map[string]any{
		"block_account": payer, "amount": priceRaw, "confirmed": "true", "subtype": "send", "local_timestamp": "1763200000",
		"contents": map[string]any{"link_as_account": burn, "representative": representative},
	}
	for name, value := range changes {
		if name == "link_as_account" || name == "representative" {
			b["contents"].(map[string]any)[name] = value
		} else {
			b[name] = value
		}
	}
	data, _ := json.Marshal(b)
	return string(data)
}

func TestVerify(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(nodeURL, http.StatusOK, block(nil))

	receipt, err := g.Verify(context.Background(), tx, url.Values{"hash": {strings.ToLower(hash)}})
	if err != nil {
		t.Fatal(err)
	}

	if receipt.ReferenceID != hash || receipt.Details["payer"] != payer || receipt.Details["amountRaw"] != priceRaw {
		t.Errorf("receipt = %+v", receipt)
	}
	want := map[string]any{"action": "block_info", "json_block": "true", "hash": hash}
	if body := server.Request(0).JSON(t); !reflect.DeepEqual(body, want) {
		t.Errorf("request = %v, want %v", body, want)
	}
}

func TestVerifyTwiceGivesTheReceiptAgain(t *testing.T) {
	g, server := newGateway(t)
	server.JSON(nodeURL, http.StatusOK, block(nil))
	if _, err := g.Verify(context.Background(), tx, url.Values{"hash": {hash}}); err != nil {
		t.Fatal(err)
	}

	receipt, err := g.Verify(context.Background(), tx, url.Values{"hash": {hash}})

	if gatewaytest.Error(t, err, nano.Name, gopay.OpVerify); !errors.Is(err, gopay.ErrAlreadyVerified) {
		t.Errorf("error = %v, want %v", err, gopay.ErrAlreadyVerified)
	}
	if receipt == nil || receipt.ReferenceID != hash {
		t.Errorf("receipt = %+v, want the receipt of the payment", receipt)
	}
}

func TestVerifyWaitsForTheConfirmation(t *testing.T) {
	g, server := newGateway(t)
	server.Sequence(nodeURL,
		gatewaytest.Answer{Status: http.StatusOK, Body: block(map[string]any{"confirmed": "false"})},
		gatewaytest.Answer{Status: http.StatusOK, Body: block(map[string]any{"confirmed": true})},
	)

	if _, err := g.Verify(context.Background(), tx, url.Values{"hash": {hash}}); err != nil {
		t.Fatal(err)
	}

	if n := len(server.Requests()); n != 2 {
		t.Errorf("the node got %d requests, want 2", n)
	}
}

func TestVerifyFails(t *testing.T) {
	tests := map[string]struct {
		params url.Values
		status int
		answer string
		want   error
		reads  int
	}{
		"without a hash":     {params: url.Values{}, want: gopay.ErrMissingData},
		"with a wrong hash":  {params: url.Values{"hash": {"../" + hash[3:]}}, want: gopay.ErrMissingData},
		"not confirmed":      {answer: block(map[string]any{"confirmed": "false"}), want: gopay.ErrPending, reads: 3},
		"not found":          {answer: `{"error":"Block not found"}`, want: gopay.ErrNotPaid, reads: 1},
		"not a send":         {answer: block(map[string]any{"subtype": "receive"}), want: gopay.ErrMismatch, reads: 1},
		"to another account": {answer: block(map[string]any{"link_as_account": payer}), want: gopay.ErrMismatch, reads: 1},
		"of less":            {answer: block(map[string]any{"amount": "49999999999999999999999999999"}), want: gopay.ErrMismatch, reads: 1},
		"of more":            {answer: block(map[string]any{"amount": "50000000000000000000000000001"}), want: gopay.ErrMismatch, reads: 1},
		"not bound":          {answer: block(map[string]any{"representative": burn}), want: gopay.ErrMismatch, reads: 1},
		"too old":            {answer: block(map[string]any{"local_timestamp": "1763000000"}), want: gopay.ErrMismatch, reads: 1},
		"refused":            {status: http.StatusInternalServerError, answer: `{"error":"Internal"}`, reads: 1},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			g, server := newGateway(t, func(c *nano.Config) { c.MaxAge = time.Hour })
			if test.answer != "" {
				server.JSON(nodeURL, cmp.Or(test.status, http.StatusOK), test.answer)
			}
			params := test.params
			if params == nil {
				params = url.Values{"hash": {hash}}
			}

			_, err := g.Verify(context.Background(), tx, params)

			if gatewaytest.Error(t, err, nano.Name, gopay.OpVerify); test.want != nil && !errors.Is(err, test.want) {
				t.Errorf("error = %v, want %v", err, test.want)
			}
			if n := len(server.Requests()); n != test.reads {
				t.Errorf("the node got %d requests, want %d", n, test.reads)
			}
		})
	}
}

func TestVerifyDoesNotFollowTheRedirectsOfTheNode(t *testing.T) {
	g, server := newGateway(t)
	server.Handle(nodeURL, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://node.test/elsewhere", http.StatusTemporaryRedirect)
	})
	server.JSON("POST node.test/elsewhere", http.StatusOK, block(nil))

	_, err := g.Verify(context.Background(), tx, url.Values{"hash": {hash}})

	gatewaytest.Error(t, err, nano.Name, gopay.OpVerify)
	if n := len(server.Requests()); n != 1 {
		t.Errorf("the node got %d requests, want 1", n)
	}
}

func TestName(t *testing.T) {
	if got := new(nano.Gateway).Name(); got != nano.Name {
		t.Errorf("Name() = %q, want %q", got, nano.Name)
	}
}

var _ gopay.Gateway = (*nano.Gateway)(nil)
