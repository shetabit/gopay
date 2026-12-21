// Package toman is the escrow gateway of Toman, https://toman.ir.
package toman

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "toman"

// Config configures the gateway.
type Config struct {
	BaseURL    string // empty means https://escrow-api.toman.ir/api/v1
	ShopSlug   string // required
	AuthCode   string // required
	HTTPClient *http.Client
}

// Deal is the option of the deal of the payment, in the JSON object that
// the API of Toman takes. A purchase needs it.
type Deal json.RawMessage

// Gateway returns the name of the gateway that takes the option.
func (Deal) Gateway() string { return Name }

// MarshalJSON returns the deal.
func (d Deal) MarshalJSON() ([]byte, error) { return json.RawMessage(d).MarshalJSON() }

// Gateway is the gateway of Toman.
type Gateway struct {
	cfg  Config
	auth string
	http httpx.Client
}

// New returns the gateway of Toman.
func New(cfg Config) (*Gateway, error) {
	if cfg.ShopSlug == "" || cfg.AuthCode == "" {
		return nil, errors.New("toman: the config needs a shop slug and an auth code")
	}
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, "https://escrow-api.toman.ir/api/v1"), "/")
	auth := "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.ShopSlug+":"+cfg.AuthCode))
	return &Gateway{cfg: cfg, auth: auth, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call calls the deals of the shop, and decodes the answer into v. It
// fails with the errors of the answer unless the answer is a success.
func (g *Gateway) call(ctx context.Context, method, path string, body, v any) error {
	resp, err := g.http.JSON(ctx, method, g.cfg.BaseURL+"/users/me/shops/"+url.PathEscape(g.cfg.ShopSlug)+"/deals"+path,
		http.Header{"Authorization": {g.auth}}, body)
	if err != nil {
		return err
	}
	if !resp.OK() {
		var a struct {
			Errors []string `json:"errors"`
		}
		_ = resp.Decode(&a)
		return &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: cmp.Or(strings.Join(a.Errors, " | "), resp.Text())}
	}
	if v == nil || len(resp.Body) == 0 {
		return nil
	}
	return resp.Decode(v)
}

// Purchase makes the deal of the Deal option, and sends the payer to fund
// it.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	if err := kit.Positive(inv.Amount); err != nil {
		return nil, err
	}
	var deal Deal
	for _, o := range inv.Options {
		d, ok := o.(Deal)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		deal = d
	}
	if deal == nil {
		return nil, fmt.Errorf("%w: Toman needs the Deal option", gopay.ErrMissingData)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(deal, &object); err != nil || object == nil {
		return nil, errors.New("the deal is not a JSON object")
	}
	var a struct {
		TraceNumber kit.Text `json:"trace_number"`
	}
	if err := g.call(ctx, http.MethodPost, "", deal, &a); err != nil {
		return nil, err
	}
	if a.TraceNumber == "" {
		return nil, errors.New("پرداخت با مشکل مواجه شد، لطفا با ما در ارتباط باشید")
	}
	tx := gopay.Transaction{Gateway: Name, ID: a.TraceNumber.String(), OrderID: kit.OrderID(inv), Amount: inv.Amount}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodGet, URL: g.cfg.BaseURL + "/deals/" + url.PathEscape(tx.ID) + "/redirect",
	}}, nil
}

// Verify confirms the funded deal. The callback has the parameter state,
// which is funded for a deal the payer funded.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if state := params.Get("state"); state != "funded" {
		return nil, &kit.Refusal{Code: state, Message: "پرداخت انجام نشد", Err: gopay.ErrNotPaid}
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	if err := g.call(ctx, http.MethodPatch, "/"+url.PathEscape(tx.ID)+"/verify", nil, nil); err != nil {
		return nil, err
	}
	tx.ReferenceID = tx.ID
	return &gopay.Receipt{Transaction: tx, Details: kit.Params(params, "state")}, nil
}
