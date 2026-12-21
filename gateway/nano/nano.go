// Package nano is the gateway of Nano (XNO), https://nano.org: the payer
// sends the amount to the account of the shop, and Verify reads the send
// from the ledger of a node. It needs no key, no seed and no third party.
//
// A send pays an invoice once the network confirms it, if it sends the
// amount of the invoice to the account of the shop with the representative
// that binds it to the order: option C of the xno-binding v1 standard,
// https://github.com/dhyabi2/xno-call-binding. The Claims of the config
// remember the sends that paid, so that a send pays once.
package nano

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "nano"

// Config configures the gateway.
type Config struct {
	NodeURL        string // required: the RPC URL of a node you trust, whose ledger has the payments
	PayTo          string // required: the account the payments are sent to; no key or seed is needed
	Claims         Claims // required: where the sends that paid are remembered
	PaymentPageURL string // required: your page that shows the payer what to send
	CallbackURL    string // where your payment page sends the payer back to, unless the invoice has its own

	MaxAge            time.Duration // how long a send pays after the node first saw it; zero means a day
	ConfirmationTries int           // how often Verify reads a send that is not confirmed yet; zero means 3
	ConfirmationDelay time.Duration // the time between two of those reads; zero means a second

	// HTTPClient reaches the node, whose redirects are not followed. nil
	// means a client that gives up after 10 seconds.
	HTTPClient *http.Client
}

// Gateway is the gateway of Nano.
type Gateway struct {
	cfg  Config
	http httpx.Client
	now  func() time.Time
}

// New returns the gateway of Nano.
func New(cfg Config) (*Gateway, error) {
	switch {
	case cfg.NodeURL == "":
		return nil, errors.New("nano: the config has no node")
	case cfg.Claims == nil:
		return nil, errors.New("nano: the config has no claims")
	case cfg.PaymentPageURL == "":
		return nil, errors.New("nano: the config has no payment page")
	}
	cfg.PayTo = strings.TrimSpace(cfg.PayTo)
	if _, err := publicKey(cfg.PayTo); err != nil {
		return nil, fmt.Errorf("nano: the account to pay to: %w", err)
	}
	cfg.MaxAge = cmp.Or(cfg.MaxAge, 24*time.Hour)
	cfg.ConfirmationTries = max(cmp.Or(cfg.ConfirmationTries, 3), 1)
	cfg.ConfirmationDelay = cmp.Or(cfg.ConfirmationDelay, time.Second)
	client := http.Client{Timeout: 10 * time.Second}
	if cfg.HTTPClient != nil {
		client = *cfg.HTTPClient
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: &client}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Purchase sends the payer to the payment page, with the terms of the send
// in its fields: the account, the amount in raw, the representative and
// the order. The invoice is in XNO, and the transaction id is its order id.
// It sends no request.
func (g *Gateway) Purchase(_ context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	price, err := raw(inv.Amount)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	tx.ID = tx.OrderID
	fields := map[string]string{
		"account":        g.cfg.PayTo,
		"amount":         price,
		"representative": representative(tx.ID, g.cfg.PayTo, price),
		"order":          tx.ID,
	}
	if callback := cmp.Or(inv.CallbackURL, g.cfg.CallbackURL); callback != "" {
		fields["callback"] = callback
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: g.cfg.PaymentPageURL, Fields: fields}}, nil
}

// Verify checks that the send of the hash parameter pays the transaction,
// and claims it. A send the network has not confirmed yet fails with
// gopay.ErrPending, one that pays another invoice with gopay.ErrMismatch,
// and one claimed for the transaction before with gopay.ErrAlreadyVerified
// along with its receipt. The reference id of the receipt is the hash.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	hash := strings.ToUpper(strings.TrimSpace(params.Get("hash")))
	if !blockHash.MatchString(hash) {
		return nil, fmt.Errorf("%w: the callback has no valid block hash", gopay.ErrMissingData)
	}
	price, err := raw(tx.Amount)
	if err != nil {
		return nil, err
	}
	b, err := g.confirmedBlock(ctx, hash)
	if err != nil {
		return nil, err
	}
	if err := b.pays(g.cfg.PayTo, price, representative(tx.ID, g.cfg.PayTo, price), g.cfg.MaxAge, g.now()); err != nil {
		return nil, err
	}
	tx.ReferenceID = hash
	receipt := &gopay.Receipt{Transaction: tx, Details: map[string]string{"orderId": tx.ID, "amountRaw": price, "payer": b.Account}}
	switch claimed, err := g.cfg.Claims.Claim(ctx, hash, tx.ID); {
	case err != nil:
		return nil, err
	case !claimed:
		return receipt, &kit.Refusal{Message: "the send was verified for the order before", Err: gopay.ErrAlreadyVerified}
	}
	return receipt, nil
}

// block is the block_info answer of a node, with a JSON block.
type block struct {
	Account   string          `json:"block_account"`
	Amount    string          `json:"amount"`
	Confirmed json.RawMessage `json:"confirmed"`
	Subtype   string          `json:"subtype"`
	Seen      kit.Text        `json:"local_timestamp"`
	Contents  struct {
		Destination    string `json:"link_as_account"`
		Representative string `json:"representative"`
	} `json:"contents"`
	Error string `json:"error"`
}

// confirmed tells whether the network confirmed the block.
func (b *block) confirmed() bool {
	c := string(b.Confirmed)
	return c == "true" || c == `"true"`
}

var rawAmount = regexp.MustCompile(`^[0-9]{1,39}$`)

// pays fails with gopay.ErrMismatch unless the block is a send of the
// price to the account with the representative, which the node saw less
// than maxAge ago.
func (b *block) pays(payTo, price, rep string, maxAge time.Duration, now time.Time) error {
	var problem string
	switch seen, err := strconv.ParseInt(b.Seen.String(), 10, 64); {
	case b.Subtype != "send" || b.Account == "":
		problem = "the block is not a send"
	case !rawAmount.MatchString(b.Amount):
		problem = "the amount of the block is not a number of raw"
	case !sameAccount(b.Contents.Destination, payTo):
		problem = "the send does not pay the account of the shop"
	case strings.TrimLeft(b.Amount, "0") != price:
		problem = "the send is not of the amount of the invoice"
	case !sameAccount(b.Contents.Representative, rep):
		problem = "the send is not bound to the invoice: its representative is another"
	case err != nil || seen <= 0 || now.Sub(time.Unix(seen, 0)).Abs() > maxAge:
		problem = "the send is older than an invoice takes"
	default:
		return nil
	}
	return &kit.Refusal{Message: problem, Err: gopay.ErrMismatch}
}

// confirmedBlock reads the block until the network confirms it, as often
// as the config says.
func (g *Gateway) confirmedBlock(ctx context.Context, hash string) (*block, error) {
	for try := 1; ; try++ {
		b, err := g.block(ctx, hash)
		if err != nil || b.confirmed() {
			return b, err
		}
		if try == g.cfg.ConfirmationTries {
			return nil, &kit.Refusal{Message: "the network has not confirmed the send yet, verify the payment later", Err: gopay.ErrPending}
		}
		timer := time.NewTimer(g.cfg.ConfirmationDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// block reads the block from the node.
func (g *Gateway) block(ctx context.Context, hash string) (*block, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.NodeURL, nil, map[string]string{
		"action": "block_info", "json_block": "true", "hash": hash,
	})
	if err != nil {
		return nil, err
	}
	var b block
	decodeErr := resp.Decode(&b)
	switch {
	case b.Error == "Block not found":
		return nil, &kit.Refusal{Message: "the node does not know the send", Err: gopay.ErrNotPaid}
	case !resp.OK() || b.Error != "":
		return nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: "the node did not return the block: " + cmp.Or(b.Error, "no block")}
	case decodeErr != nil:
		return nil, decodeErr
	}
	return &b, nil
}
