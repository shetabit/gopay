// Package bajet is the gateway of JetPay of Bajet, https://mybajet.ir, which
// sells on credit and in cash.
package bajet

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "bajet"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL         string // empty means https://jetpay.mybajet.ir
	Username        string
	Password        string
	TerminalID      string
	CallbackURL     string // where the gateway sends the payer back to; empty means the one of the terminal
	AmountsInTomans bool   // the terminal takes amounts in tomans, not rials
	HTTPClient      *http.Client
}

// Basket is the option of the items of the payment.
type Basket []BasketItem

// Gateway returns the name of the gateway that takes the option.
func (Basket) Gateway() string { return Name }

// BasketItem is an item of a basket, as Bajet takes it.
type BasketItem struct {
	Brand       string `json:"brand"`
	ProductType int    `json:"productType"`
	Count       int    `json:"count"`
}

// Gateway is the gateway of Bajet.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
}

// New returns the gateway of Bajet.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" || cfg.TerminalID == "" {
		return nil, errors.New("bajet: the config needs a username, a password and a terminal id")
	}
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, "https://jetpay.mybajet.ir"), "/")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

func (g *Gateway) amount(m gopay.Money) (int64, error) {
	if g.cfg.AmountsInTomans {
		return kit.Tomans(m)
	}
	return kit.Rials(m)
}

type orderRequest struct {
	OrderID     string `json:"orderId"`
	Amount      int64  `json:"amount"`
	ReturnURL   string `json:"returnUrl,omitempty"`
	Mobile      string `json:"mobile,omitempty"`
	NationalID  string `json:"nationalId,omitempty"`
	BasketItems Basket `json:"basketItems,omitempty"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice takes the Basket option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	amount, err := g.amount(inv.Amount)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	body := orderRequest{
		OrderID:    tx.OrderID,
		Amount:     amount,
		ReturnURL:  cmp.Or(inv.CallbackURL, g.cfg.CallbackURL),
		Mobile:     kit.Mobile(inv.Payer.Mobile),
		NationalID: inv.Payer.NationalCode,
	}
	for _, o := range inv.Options {
		basket, ok := o.(Basket)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		for _, item := range basket {
			if item.Brand == "" || item.Count <= 0 || item.ProductType < 0 {
				return nil, fmt.Errorf("%w: an item of the basket needs a brand and a count", gopay.ErrMissingData)
			}
		}
		body.BasketItems = basket
	}
	var a struct {
		ReferenceID string `json:"referenceId"`
		ReferURL    string `json:"referUrl"`
	}
	if _, err := g.call(ctx, "order", body, &a); err != nil {
		return nil, err
	}
	if u, err := url.Parse(a.ReferURL); err != nil || a.ReferenceID == "" || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("the answer of the gateway has no reference or no secure URL: %q", a.ReferURL)
	}
	tx.ID = a.ReferenceID
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: a.ReferURL}}, nil
}

type inquiry struct {
	ReferenceID string   `json:"referenceId"`
	OrderID     string   `json:"orderId"`
	Amount      kit.Text `json:"amount"`
	FinalStatus string   `json:"finalStatus"`
}

// inquire asks the payment of the gateway, and fails with gopay.ErrMismatch
// unless it is the payment of the transaction.
func (g *Gateway) inquire(ctx context.Context, tx gopay.Transaction) (*inquiry, map[string]any, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, nil, err
	}
	var in inquiry
	fields, err := g.call(ctx, "inquiry", map[string]string{"referenceId": tx.ID}, &in)
	if err != nil {
		return nil, nil, err
	}
	if in.ReferenceID != tx.ID || tx.OrderID != "" && in.OrderID != tx.OrderID {
		return nil, nil, &kit.Refusal{Message: "the payment of the gateway is of another order", Err: gopay.ErrMismatch}
	}
	return &in, fields, nil
}

// Verify confirms the payment. The callback has the parameter id, which
// Verify checks; it trusts nothing else of the callback.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "id", tx.ID); err != nil {
		return nil, err
	}
	amount, err := g.amount(tx.Amount)
	if err != nil {
		return nil, err
	}
	in, fields, err := g.inquire(ctx, tx)
	if err != nil {
		return nil, err
	}
	if in.Amount.String() != strconv.FormatInt(amount, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = tx.ID
	switch in.FinalStatus {
	case "SUCCESS":
	case "VERIFIED":
		return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)},
			&kit.Refusal{Code: in.FinalStatus, Message: "the payment was verified before", Err: gopay.ErrAlreadyVerified}
	case "INIT", "PEND":
		return nil, &kit.Refusal{Code: in.FinalStatus, Message: "the payer has not paid yet", Err: gopay.ErrPending}
	default:
		return nil, &kit.Refusal{Code: in.FinalStatus, Message: "the payer did not pay", Err: gopay.ErrNotPaid}
	}
	var v struct {
		ReferenceID  string   `json:"referenceId"`
		OrderID      string   `json:"orderId"`
		CreditAmount kit.Text `json:"creditAmount"`
		CashAmount   kit.Text `json:"cashAmount"`
	}
	fields, err = g.call(ctx, "verify", map[string]string{"referenceId": tx.ID}, &v)
	if err != nil {
		return nil, err
	}
	credit, errCredit := strconv.ParseInt(v.CreditAmount.String(), 10, 64)
	cash, errCash := strconv.ParseInt(v.CashAmount.String(), 10, 64)
	if v.ReferenceID != tx.ID || v.OrderID != in.OrderID || errCredit != nil || errCash != nil ||
		credit < 0 || credit > amount || cash != amount-credit {
		return nil, &kit.Refusal{Message: "the verified payment is of another order or amount", Err: gopay.ErrMismatch}
	}
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

var statuses = map[string]gopay.Status{
	"INIT":     gopay.StatusPending,
	"PEND":     gopay.StatusPending,
	"SUCCESS":  gopay.StatusPaid,
	"VERIFIED": gopay.StatusSettled,
	"REVERSE":  gopay.StatusRefunded,
	"REFUND":   gopay.StatusRefunded,
	"FAILED":   gopay.StatusFailed,
}

// Inquire tells the status of the payment.
func (g *Gateway) Inquire(ctx context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	in, fields, err := g.inquire(ctx, tx)
	if err != nil {
		return nil, kit.Wrap(Name, gopay.OpInquire, err)
	}
	status, ok := statuses[in.FinalStatus]
	if !ok {
		status = gopay.StatusUnknown
	}
	return &gopay.Inquiry{Gateway: Name, Status: status, Details: kit.Details(fields)}, nil
}

type answer struct {
	Status  kit.Text        `json:"status"`
	Success bool            `json:"success"`
	Result  json.RawMessage `json:"result"`
}

// fetch gets an access token, which serves one call, as Bajet does not
// tell how long it lasts.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	var a struct {
		Token string `json:"token"`
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+"/api/v1/jetpay/token", nil, map[string]string{
		"username": g.cfg.Username, "password": g.cfg.Password, "terminalId": g.cfg.TerminalID,
	})
	if err != nil {
		return "", 0, err
	}
	if _, err := result("token", resp, &a); err != nil {
		return "", 0, err
	}
	if a.Token == "" {
		return "", 0, errors.New("the gateway gave no token")
	}
	return a.Token, 0, nil
}

// call posts the operation to the API with a token, and returns its result
// as v and as fields.
func (g *Gateway) call(ctx context.Context, operation string, body, v any) (map[string]any, error) {
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		return g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+"/api/v1/jetpay/"+operation,
			http.Header{"Authorization": {"Bearer " + token}}, body)
	})
	if err != nil {
		return nil, err
	}
	return result(operation, resp, v)
}

// result returns the result of the answer of the operation as v and as
// fields, and fails with the refusal of the gateway unless it is a success.
func result(operation string, resp *httpx.Response, v any) (map[string]any, error) {
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	status, _ := strconv.Atoi(a.Status.String())
	if !resp.OK() || status >= 400 || !a.Success {
		var e struct {
			Error struct {
				Code    kit.Text `json:"code"`
				Message string   `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(a.Result, &e)
		return nil, &kit.Refusal{
			Code:    cmp.Or(e.Error.Code.String(), strconv.Itoa(resp.Status)),
			Message: cmp.Or(e.Error.Message, "Bajet "+operation+" request failed."),
		}
	}
	var fields map[string]any
	if err := kit.Decode(a.Result, &fields); err != nil || fields == nil {
		return nil, resp.Unexpected(errors.New("the answer has no result"))
	}
	if err := json.Unmarshal(a.Result, v); err != nil {
		return nil, resp.Unexpected(err)
	}
	return fields, nil
}
