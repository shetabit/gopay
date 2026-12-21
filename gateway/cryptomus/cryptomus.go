// Package cryptomus is the gateway of Cryptomus, https://cryptomus.com,
// which takes payments in cryptocurrencies.
package cryptomus

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "cryptomus"

const (
	paymentURL = "https://api.cryptomus.com/v1/payment"
	infoURL    = "https://api.cryptomus.com/v1/payment/info"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required: the UUID of the merchant
	APIKey      string // required: the payment API key of the merchant
	CallbackURL string // where the payer goes back to, unless the invoice has its own
	WebhookURL  string // where Cryptomus posts the status of the payment; empty means nowhere
	HTTPClient  *http.Client
}

// Gateway is the gateway of Cryptomus.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Cryptomus.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.APIKey == "" {
		return nil, errors.New("cryptomus: the config needs a merchant id and an api key")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call posts the signed body to the API, and returns the result of its
// answer. It fails with the refusal of the gateway unless the state of the
// answer is 0.
func (g *Gateway) call(ctx context.Context, url string, body any) (map[string]any, error) {
	data, err := httpx.Marshal(body)
	if err != nil {
		return nil, err
	}
	sum := md5.Sum([]byte(base64.StdEncoding.EncodeToString(data) + g.cfg.APIKey))
	resp, err := g.http.Do(ctx, http.MethodPost, url, http.Header{
		"Accept":       {"application/json"},
		"Content-Type": {"application/json"},
		"merchant":     {g.cfg.MerchantID},
		"sign":         {hex.EncodeToString(sum[:])},
	}, data)
	if err != nil {
		return nil, err
	}
	var a struct {
		State   *kit.Text       `json:"state"`
		Message string          `json:"message"`
		Errors  json.RawMessage `json:"errors"`
		Result  json.RawMessage `json:"result"`
	}
	_ = resp.Decode(&a)
	var result map[string]any
	if !resp.OK() || a.State == nil || *a.State != "0" || kit.Decode(a.Result, &result) != nil || result == nil {
		return nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: cmp.Or(a.Message, fieldErrors(a.Errors), "The gateway refused the request.")}
	}
	return result, nil
}

// fieldErrors returns the errors of the fields, in their order.
func fieldErrors(raw json.RawMessage) string {
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return ""
	}
	var messages []string
	for d.More() {
		field, err := d.Token()
		if err != nil {
			break
		}
		var list []string
		var value json.RawMessage
		if d.Decode(&value) != nil {
			break
		}
		if json.Unmarshal(value, &list) != nil {
			var one string
			_ = json.Unmarshal(value, &one)
			list = []string{one}
		}
		for _, m := range list {
			messages = append(messages, field.(string)+": "+m)
		}
	}
	return strings.Join(messages, "; ")
}

// Purchase makes the invoice of the payment and sends the payer to pay
// it. The amount is in its own currency, and the order id of Cryptomus is
// the order id of the transaction.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	if err := kit.Positive(inv.Amount); err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	request := map[string]string{
		"amount":      inv.Amount.Decimal(),
		"currency":    string(inv.Amount.Currency),
		"order_id":    tx.OrderID,
		"url_return":  callback,
		"url_success": callback,
	}
	if g.cfg.WebhookURL != "" {
		request["url_callback"] = g.cfg.WebhookURL
	}
	result, err := g.call(ctx, paymentURL, request)
	if err != nil {
		return nil, err
	}
	details := kit.Details(result)
	if tx.ID = details["uuid"]; tx.ID == "" || details["url"] == "" {
		return nil, errors.New("the answer of the gateway has no invoice")
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: details["url"]}}, nil
}

// info returns the details of the invoice of the transaction.
func (g *Gateway) info(ctx context.Context, tx gopay.Transaction) (map[string]string, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	result, err := g.call(ctx, infoURL, map[string]string{"uuid": tx.ID})
	if err != nil {
		return nil, err
	}
	return kit.Details(result), nil
}

// Verify checks that the invoice is paid: Cryptomus needs no confirmation,
// so the callback needs no parameters. The reference id of the receipt is
// the hash of the blockchain transaction. An invoice still waiting for its
// payment or its confirmation fails with gopay.ErrPending.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	details, err := g.info(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch status := details["payment_status"]; status {
	case "paid", "paid_over":
	case "process", "check", "confirm_check", "wrong_amount_waiting", "locked":
		return nil, &kit.Refusal{Code: status, Message: "the invoice waits for its payment", Err: gopay.ErrPending}
	default:
		return nil, &kit.Refusal{Code: status, Message: "the invoice is not paid", Err: gopay.ErrNotPaid}
	}
	tx.ReferenceID = cmp.Or(details["txid"], details["uuid"])
	return &gopay.Receipt{Transaction: tx, Details: details}, nil
}

// Inquire tells the status of the invoice.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	details, err := g.info(ctx, tx)
	if err != nil {
		return nil, kit.Wrap(Name, gopay.OpInquire, err)
	}
	return &gopay.Inquiry{Gateway: Name, Status: cmp.Or(statuses[details["payment_status"]], gopay.StatusUnknown), Details: details}, nil
}

var statuses = map[string]gopay.Status{
	"paid":                 gopay.StatusSettled,
	"paid_over":            gopay.StatusSettled,
	"process":              gopay.StatusPending,
	"check":                gopay.StatusPending,
	"confirm_check":        gopay.StatusPending,
	"wrong_amount_waiting": gopay.StatusPending,
	"locked":               gopay.StatusPending,
	"cancel":               gopay.StatusCanceled,
	"fail":                 gopay.StatusFailed,
	"system_fail":          gopay.StatusFailed,
	"wrong_amount":         gopay.StatusFailed,
	"refund_process":       gopay.StatusSettled,
	"refund_fail":          gopay.StatusSettled,
	"refund_paid":          gopay.StatusRefunded,
}
