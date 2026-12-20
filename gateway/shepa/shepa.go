// Package shepa is the gateway of Shepa, https://shepa.com.
package shepa

import (
	"context"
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
const Name = "shepa"

// Config configures the gateway.
type Config struct {
	APIKey      string // required, unless Sandbox is set
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one
	Sandbox     bool   // use the sandbox of the gateway, with its test api key if APIKey is empty
	HTTPClient  *http.Client
}

// Gateway is the gateway of Shepa.
type Gateway struct {
	cfg  Config
	base string
	http httpx.Client
}

// New returns the gateway of Shepa.
func New(cfg Config) (*Gateway, error) {
	base := "https://merchant.shepa.com"
	if cfg.Sandbox {
		base = "https://sandbox.shepa.com"
		if cfg.APIKey == "" {
			cfg.APIKey = "sandbox"
		}
	}
	if cfg.APIKey == "" {
		return nil, errors.New("shepa: the config has no api key")
	}
	return &Gateway{cfg: cfg, base: base, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

type answer struct {
	Result *struct {
		Token   string   `json:"token"`
		RefID   kit.Text `json:"refid"`
		Amount  kit.Text `json:"amount"`
		CardPan string   `json:"card_pan"`
	} `json:"result"`
	Error  json.RawMessage `json:"error"`
	Errors json.RawMessage `json:"errors"`
}

// refusal returns the refusal in the answer, if it has one.
func (a *answer) refusal() *kit.Refusal {
	for _, raw := range []json.RawMessage{a.Error, a.Errors} {
		var messages []string
		if json.Unmarshal(raw, &messages) == nil && len(messages) > 0 {
			return &kit.Refusal{Message: strings.Join(messages, ", ")}
		}
		var message string
		if json.Unmarshal(raw, &message) == nil && message != "" {
			return &kit.Refusal{Message: message}
		}
	}
	return nil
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
	card, err := kit.Card(inv)
	if err != nil {
		return nil, err
	}
	form := url.Values{"api": {g.cfg.APIKey}, "amount": {strconv.FormatInt(rials, 10)}, "callback": {callback}}
	for name, value := range map[string]string{
		"mobile":      kit.Mobile(inv.Payer.Mobile),
		"email":       inv.Payer.Email,
		"cardnumber":  card,
		"description": kit.Description(inv, g.cfg.Description),
	} {
		if value != "" {
			form.Set(name, value)
		}
	}
	resp, err := g.http.Form(ctx, http.MethodPost, g.base+"/api/v1/token", nil, form)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if r := a.refusal(); r != nil {
		return nil, r
	}
	if a.Result == nil || a.Result.Token == "" {
		return nil, resp.Unexpected(errors.New("no token"))
	}
	tx := gopay.Transaction{Gateway: Name, ID: a.Result.Token, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: g.base + "/v1/" + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	API    string `json:"api"`
	Token  string `json:"token"`
	Amount int64  `json:"amount"`
}

// Verify confirms the payment. The callback has the parameters status and
// token.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if params.Get("status") != "success" {
		return nil, &kit.Refusal{Message: "تراکنش از سوی کاربر لغو شد.", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.base+"/api/v1/verify", nil,
		verifyRequest{API: g.cfg.APIKey, Token: tx.ID, Amount: rials})
	if err != nil {
		return nil, err
	}
	var (
		a      answer
		fields struct {
			Result map[string]any `json:"result"`
		}
	)
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if r := a.refusal(); r != nil {
		return nil, r
	}
	switch {
	case a.Result == nil || a.Result.RefID == "":
		return nil, resp.Unexpected(errors.New("no reference id"))
	case a.Result.Amount != "" && a.Result.Amount.String() != strconv.FormatInt(rials, 10):
		return nil, &kit.Refusal{Message: "the gateway verified another amount", Err: gopay.ErrMismatch}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	tx.ReferenceID = a.Result.RefID.String()
	return &gopay.Receipt{Transaction: tx, Card: a.Result.CardPan, Details: kit.Details(fields.Result)}, nil
}
