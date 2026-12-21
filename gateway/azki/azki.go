// Package azki is the gateway of Azki, https://azkivam.com, which lets the
// payer pay in installments.
package azki

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "azki"

// Config configures the gateway.
type Config struct {
	BaseURL     string // empty means https://api.azkivam.com
	MerchantID  string // required
	Key         string // required: the key of the merchant, 32 bytes in hexadecimal
	CallbackURL string // where Azki sends the payer back to, unless the invoice has its own
	FallbackURL string // where Azki sends the payer back to after a failure; empty means the callback URL
	Description string // the description of invoices without one; empty means "payment using azki"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Azki.
type Gateway struct {
	cfg   Config
	block cipher.Block
	http  httpx.Client
	now   func() time.Time
}

// New returns the gateway of Azki.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.Key == "" {
		return nil, errors.New("azki: the config needs a merchant id and a key")
	}
	key, err := hex.DecodeString(cfg.Key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("azki: the key is not 32 bytes in hexadecimal")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("azki: %w", err)
	}
	cfg.BaseURL = cmp.Or(cfg.BaseURL, "https://api.azkivam.com")
	if cfg.Description == "" {
		cfg.Description = "payment using azki"
	}
	return &Gateway{cfg: cfg, block: block, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// signature signs the request to the path: Azki takes the path, the time,
// the method and the key, encrypted with the key and a zero IV.
func (g *Gateway) signature(path string) string {
	plain := []byte(fmt.Sprintf("%s#%d#POST#%s", path, g.now().Unix(), g.cfg.Key))
	n := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(n)}, n)...)
	sealed := make([]byte, len(plain))
	cipher.NewCBCEncrypter(g.block, make([]byte, aes.BlockSize)).CryptBlocks(sealed, plain)
	return hex.EncodeToString(sealed)
}

// call posts to the API, and decodes the result of its answer into v. It
// fails with the refusal of the gateway unless the answer has the code 0.
func (g *Gateway) call(ctx context.Context, path string, body, v any) error {
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+path, http.Header{
		"Signature": {g.signature(path)}, "MerchantId": {g.cfg.MerchantID},
	}, body)
	if err != nil {
		return err
	}
	var a struct {
		RsCode *kit.Text       `json:"rsCode"`
		Result json.RawMessage `json:"result"`
	}
	if err := resp.Decode(&a); err != nil {
		return err
	}
	if !resp.OK() || a.RsCode == nil || *a.RsCode != "0" {
		code := strconv.Itoa(resp.Status)
		if a.RsCode != nil {
			code = a.RsCode.String()
		}
		return &kit.Refusal{Code: code, Message: message(messages, code)}
	}
	if err := json.Unmarshal(a.Result, v); err != nil {
		return resp.Unexpected(err)
	}
	return nil
}

type item struct {
	Name   string `json:"name"`
	Count  int    `json:"count"`
	Amount int64  `json:"amount"`
	URL    string `json:"url"`
}

// Purchase registers the payment and sends the payer to Azki. The invoice
// needs the mobile of the payer and its items, which must add up to its
// amount. The provider id of Azki is the order id of the transaction.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.NoOptions(inv); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	if inv.Payer.Mobile == "" {
		return nil, fmt.Errorf("%w: Azki needs the mobile of the payer", gopay.ErrMissingData)
	}
	invoiceItems, err := kit.Items(inv)
	if err != nil {
		return nil, err
	}
	if len(invoiceItems) == 0 {
		return nil, fmt.Errorf("%w: Azki needs the items of the invoice", gopay.ErrMissingData)
	}
	items := make([]item, len(invoiceItems))
	for i, it := range invoiceItems {
		price, err := kit.Rials(it.Price)
		if err != nil {
			return nil, err
		}
		items[i] = item{Name: it.Name, Count: it.Quantity, Amount: price, URL: it.URL}
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	var result struct {
		TicketID   kit.Text `json:"ticket_id"`
		PaymentURI string   `json:"payment_uri"`
	}
	if err := g.call(ctx, "/payment/purchase", map[string]any{
		"amount":        rials,
		"redirect_uri":  callback,
		"fallback_uri":  cmp.Or(g.cfg.FallbackURL, callback),
		"provider_id":   tx.OrderID,
		"mobile_number": kit.Mobile(inv.Payer.Mobile),
		"merchant_id":   g.cfg.MerchantID,
		"description":   kit.Description(inv, g.cfg.Description),
		"items":         items,
	}, &result); err != nil {
		return nil, err
	}
	if tx.ID = result.TicketID.String(); tx.ID == "" || result.PaymentURI == "" {
		return nil, errors.New("the answer of the gateway has no ticket")
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodGet, URL: result.PaymentURI, Fields: map[string]string{"ticketId": tx.ID},
	}}, nil
}

// status returns the status of the ticket of the transaction.
func (g *Gateway) status(ctx context.Context, tx gopay.Transaction) (string, error) {
	if err := kit.RequireID(tx); err != nil {
		return "", err
	}
	var result struct {
		Status kit.Text `json:"status"`
	}
	if err := g.call(ctx, "/payment/status", map[string]string{"ticket_id": tx.ID}, &result); err != nil {
		return "", err
	}
	return result.Status.String(), nil
}

// Verify confirms the payment that the payer finished. Azki tells the
// status of the ticket, so the callback needs no parameters. A ticket
// verified before fails with gopay.ErrAlreadyVerified along with its
// receipt.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	status, err := g.status(ctx, tx)
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = tx.ID
	receipt := &gopay.Receipt{Transaction: tx, Details: map[string]string{"status": status}}
	refusal := &kit.Refusal{Code: status, Message: "تراکنش در وضعیت " + message(statuses, status) + " است."}
	switch status {
	case "8":
	case "2", "6", "9":
		refusal.Err = gopay.ErrAlreadyVerified
		return receipt, refusal
	case "1":
		refusal.Err = gopay.ErrPending
		return nil, refusal
	default:
		refusal.Err = gopay.ErrNotPaid
		return nil, refusal
	}
	var result map[string]any
	if err := g.call(ctx, "/payment/verify", map[string]string{"ticket_id": tx.ID}, &result); err != nil {
		return nil, err
	}
	return receipt, nil
}

// Inquire tells the status of the ticket.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	status, err := g.status(ctx, tx)
	if err != nil {
		return nil, kit.Wrap(Name, gopay.OpInquire, err)
	}
	return &gopay.Inquiry{
		Gateway: Name,
		Status:  cmp.Or(inquiryStatuses[status], gopay.StatusUnknown),
		Details: map[string]string{"status": status},
	}, nil
}

var inquiryStatuses = map[string]gopay.Status{
	"1": gopay.StatusPending,
	"8": gopay.StatusPaid,
	"2": gopay.StatusVerified,
	"9": gopay.StatusVerified,
	"6": gopay.StatusSettled,
	"3": gopay.StatusRefunded,
	"4": gopay.StatusFailed,
	"5": gopay.StatusCanceled,
	"7": gopay.StatusFailed,
}

func message(messages map[string]string, code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

var messages = map[string]string{
	"1":  "Internal Server Error",
	"2":  "Resource Not Found",
	"4":  "Malformed Data",
	"5":  "Data Not Found",
	"15": "Access Denied",
	"16": "Transaction already reversed",
	"17": "Ticket Expired",
	"18": "Signature Invalid",
	"19": "Ticket unpayable",
	"20": "Ticket customer mismatch",
	"21": "Insufficient Credit",
	"28": "Unverifiable ticket due to status",
	"32": "Invalid Invoice Data",
	"33": "Contract is not started",
	"34": "Contract is expired",
	"44": "Validation exception",
	"51": "Request data is not valid",
	"59": "Transaction not reversible",
	"60": "Transaction must be in verified state",
}

var statuses = map[string]string{
	"1": "Created",
	"2": "Verified",
	"3": "Reversed",
	"4": "Failed",
	"5": "Canceled",
	"6": "Settled",
	"7": "Expired",
	"8": "Done",
	"9": "Settle Queue",
}
