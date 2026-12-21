// Package refah is the gateway of Refah Bank, https://refah-bank.ir, which
// Pardakht Novin Arian runs.
package refah

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "refah"

const (
	purchaseURL = "https://pna.shaparak.ir/refipg/api/purchase"
	confirmURL  = "https://pna.shaparak.ir/refipg/api/confirm-transaction"
	payURL      = "https://pna.shaparak.ir/refui"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	Username       string
	Password       string
	TerminalNumber string
	CallbackURL    string // where the gateway sends the payer back to, unless the invoice has its own
	Description    string // the description of invoices without one; empty means "payment using refah"
	HTTPClient     *http.Client
}

// Gateway is the gateway of Refah Bank.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Refah Bank.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" || cfg.TerminalNumber == "" {
		return nil, errors.New("refah: the config needs a username, a password and a terminal number")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using refah"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type purchaseRequest struct {
	UserName       string `json:"userName"`
	Password       string `json:"password"`
	Amount         int64  `json:"amount"`
	CallBack       string `json:"callBack"`
	CelNo          string `json:"celNo,omitempty"`
	AdditionalData string `json:"additionalData"`
	TerminalNumber string `json:"terminalNumber"`
	OrderID        string `json:"orderId"`
}

type confirmRequest struct {
	UserName string `json:"userName"`
	Password string `json:"password"`
	Amount   int64  `json:"amount"`
	Token    string `json:"token"`
}

type answer struct {
	Success bool `json:"success"`
	Data    struct {
		Token kit.Text `json:"token"`
		RRN   kit.Text `json:"rrn"`
	} `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

// Purchase registers the payment and sends the payer to the gateway.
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
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	a, err := g.call(ctx, purchaseURL, purchaseRequest{
		UserName:       g.cfg.Username,
		Password:       g.cfg.Password,
		Amount:         rials,
		CallBack:       callback,
		CelNo:          kit.Mobile(inv.Payer.Mobile),
		AdditionalData: kit.Description(inv, g.cfg.Description),
		TerminalNumber: g.cfg.TerminalNumber,
		OrderID:        strconv.FormatInt(kit.NumericID(tx.OrderID), 10),
	})
	if err != nil {
		return nil, err
	}
	if token, err := strconv.ParseInt(a.Data.Token.String(), 10, 64); err != nil || token <= 0 {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Data.Token.String()
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL, Fields: map[string]string{"token": tx.ID}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters status, RRN
// and Token.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	status := params.Get("status")
	if rrn, err := strconv.ParseInt(params.Get("RRN"), 10, 64); err != nil || rrn <= 0 || status != "0" {
		return nil, &kit.Refusal{Code: status, Message: "the payment failed with the status " + status, Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "Token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	a, err := g.call(ctx, confirmURL, confirmRequest{UserName: g.cfg.Username, Password: g.cfg.Password, Amount: rials, Token: tx.ID})
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = a.Data.RRN.String()
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{"rrn": tx.ReferenceID}}, nil
}

// call posts to the gateway, and fails with its refusal unless it succeeds.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*answer, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if !resp.OK() || !a.Success {
		message := "the gateway refused the request"
		if len(a.Errors) > 0 && a.Errors[0].Message != "" {
			message = a.Errors[0].Message
		}
		return nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: message}
	}
	return &a, nil
}
