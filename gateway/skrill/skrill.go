// Package skrill is the gateway of Skrill, https://www.skrill.com: Quick
// Checkout for the payments, and the Merchant Query Interface (MQI) for
// their verification.
package skrill

import (
	"cmp"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "skrill"

const (
	payURL   = "https://pay.skrill.com"
	queryURL = "https://www.skrill.com/app/query.pl"
)

// Config configures the gateway.
type Config struct {
	MerchantEmail string // required: the email address of the merchant account
	// MQIPassword is the password of the MQI, required. Enable the MQI and
	// allow the IP address of the server in the settings of the account.
	MQIPassword string
	Language    string // the language of the payment page; empty means EN
	CallbackURL string // where the payer goes back to, unless the invoice has its own
	WebhookURL  string // the status_url Skrill posts the payment to; empty means none
	HTTPClient  *http.Client
}

// Gateway is the gateway of Skrill.
type Gateway struct {
	cfg      Config
	password string
	http     httpx.Client
}

// New returns the gateway of Skrill.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantEmail == "" || cfg.MQIPassword == "" {
		return nil, errors.New("skrill: the config needs the email of the merchant and the MQI password")
	}
	cfg.Language = cmp.Or(cfg.Language, "EN")
	sum := md5.Sum([]byte(cfg.MQIPassword))
	return &Gateway{cfg: cfg, password: hex.EncodeToString(sum[:]), http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

var sessionID = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)

// Purchase prepares the payment session and sends the payer to pay it.
// The amount is in its own currency, and the transaction id of Skrill is
// the order id of the transaction.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	amount, err := decimal(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	tx.ID = tx.OrderID
	form := url.Values{
		"prepare_only":   {"1"},
		"pay_to_email":   {g.cfg.MerchantEmail},
		"transaction_id": {tx.ID},
		"amount":         {amount},
		"currency":       {string(inv.Amount.Currency)},
		"language":       {g.cfg.Language},
		"return_url":     {callback},
		"cancel_url":     {callback},
	}
	if g.cfg.WebhookURL != "" {
		form.Set("status_url", g.cfg.WebhookURL)
	}
	if inv.Payer.Email != "" {
		form.Set("pay_from_email", inv.Payer.Email)
	}
	resp, err := g.http.Form(ctx, http.MethodPost, payURL, nil, form)
	if err != nil {
		return nil, err
	}
	sid := strings.TrimSpace(resp.Text())
	if !resp.OK() || !sessionID.MatchString(sid) {
		var a struct{ Code, Message string }
		_ = resp.Decode(&a)
		return nil, &kit.Refusal{Code: cmp.Or(a.Code, strconv.Itoa(resp.Status)), Message: cmp.Or(a.Message, "the gateway did not prepare a payment session")}
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"sid": sid}}}, nil
}

// decimal returns the amount as Skrill takes it: a decimal number of at
// most two decimals, with no trailing zeros.
func decimal(m gopay.Money) (string, error) {
	if err := kit.Positive(m); err != nil {
		return "", err
	}
	whole, fraction, _ := strings.Cut(m.Decimal(), ".")
	if fraction = strings.TrimRight(fraction, "0"); len(fraction) > 2 {
		return "", fmt.Errorf("%w: Skrill takes amounts of at most two decimals, not %v", gopay.ErrInvalidAmount, m)
	}
	if fraction == "" {
		return whole, nil
	}
	return whole + "." + fraction, nil
}

// query returns the details of the transaction of the merchant, as the MQI
// tells them.
func (g *Gateway) query(ctx context.Context, tx gopay.Transaction) (map[string]string, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	resp, err := g.http.Form(ctx, http.MethodPost, queryURL, http.Header{"Accept": {"text/html"}}, url.Values{
		"action": {"status_trn"}, "email": {g.cfg.MerchantEmail}, "password": {g.password}, "trn_id": {tx.ID},
	})
	if err != nil {
		return nil, err
	}
	// The first line of the answer is the status of the query, such as
	// "200\t\tOK", and the second one the transaction, in a query string.
	status, transaction, _ := strings.Cut(strings.TrimSpace(resp.Text()), "\n")
	parts := strings.FieldsFunc(status, func(r rune) bool { return r == '\t' })
	if len(parts) == 0 || parts[0] != "200" {
		code := strconv.Itoa(resp.Status)
		if len(parts) > 0 {
			code, parts = parts[0], parts[1:]
		}
		return nil, &kit.Refusal{Code: code, Message: cmp.Or(strings.Join(parts, " "), "the gateway did not answer the query")}
	}
	values, err := url.ParseQuery(strings.TrimSpace(transaction))
	if err != nil {
		return nil, resp.Unexpected(err)
	}
	details := make(map[string]string, len(values))
	for name := range values {
		details[name] = values.Get(name)
	}
	return details, nil
}

// Verify checks that the payment is processed and that it pays the amount
// of the transaction in its currency: Skrill needs no confirmation. The
// callback has the parameter transaction_id. A pending payment fails with
// gopay.ErrPending.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "transaction_id", tx.ID); err != nil {
		return nil, err
	}
	details, err := g.query(ctx, tx)
	if err != nil {
		return nil, err
	}
	switch status := details["status"]; status {
	case "2":
	case "0":
		return nil, &kit.Refusal{Code: status, Message: messages[status], Err: gopay.ErrPending}
	default:
		return nil, &kit.Refusal{Code: status, Message: cmp.Or(messages[status], "The status of the payment is unknown."), Err: gopay.ErrNotPaid}
	}
	paid, err := gopay.ParseMoney(details["amount"], gopay.Currency(strings.ToUpper(details["currency"])))
	if err != nil || paid != tx.Amount {
		return nil, &kit.Refusal{Message: fmt.Sprintf("the payment of %v does not pay the invoice of %v", paid, tx.Amount), Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = cmp.Or(details["mb_transaction_id"], tx.ID)
	return &gopay.Receipt{Transaction: tx, Details: details}, nil
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	details, err := g.query(ctx, tx)
	if err != nil {
		return nil, kit.Wrap(Name, gopay.OpInquire, err)
	}
	return &gopay.Inquiry{Gateway: Name, Status: cmp.Or(statuses[details["status"]], gopay.StatusUnknown), Details: details}, nil
}

var statuses = map[string]gopay.Status{
	"2":  gopay.StatusSettled,
	"0":  gopay.StatusPending,
	"-1": gopay.StatusCanceled,
	"-2": gopay.StatusFailed,
	"-3": gopay.StatusRefunded,
}

var messages = map[string]string{
	"0":  "The payment is pending.",
	"-1": "The payment was cancelled.",
	"-2": "The payment failed.",
	"-3": "The payment was charged back.",
}
