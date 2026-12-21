// Package jibit is the gateway of Jibit, https://jibit.ir, through its
// payment gateway API v3.
package jibit

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
const Name = "jibit"

const apiURL = "https://napi.jibit.ir/ppg/v3"

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	SecretKey   string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using jibit"
	HTTPClient  *http.Client
}

// Wage is the option of the wage of the payment, which the payer pays on top
// of its amount.
type Wage gopay.Money

// Gateway returns the name of the gateway that takes the option.
func (Wage) Gateway() string { return Name }

// CheckPayerMobile is the option to have Jibit check that the card of the
// payer belongs to the mobile number of the payer.
type CheckPayerMobile struct{}

// Gateway returns the name of the gateway that takes the option.
func (CheckPayerMobile) Gateway() string { return Name }

// Gateway is the gateway of Jibit. Its access token serves all of its
// payments.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
}

// New returns the gateway of Jibit.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" || cfg.SecretKey == "" {
		return nil, errors.New("jibit: the config needs an api key and a secret key")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using jibit"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type purchaseRequest struct {
	Amount                 int64    `json:"amount"`
	Currency               string   `json:"currency"`
	CallbackURL            string   `json:"callbackUrl"`
	ClientReferenceNumber  string   `json:"clientReferenceNumber"`
	UserIdentifier         string   `json:"userIdentifier,omitempty"`
	Description            string   `json:"description,omitempty"`
	PayerMobileNumber      string   `json:"payerMobileNumber,omitempty"`
	PayerNationalCode      string   `json:"payerNationalCode,omitempty"`
	PayerCardNumber        string   `json:"payerCardNumber,omitempty"`
	PayerCardNumbers       []string `json:"payerCardNumbers,omitempty"`
	Wage                   int64    `json:"wage,omitempty"`
	CheckPayerMobileNumber bool     `json:"checkPayerMobileNumber,omitempty"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// payer is identified by the id, else by the mobile number. The invoice
// takes the options Wage and CheckPayerMobile.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	rials, err := kit.Rials(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	mobile := kit.Mobile(inv.Payer.Mobile)
	body := purchaseRequest{
		Amount:                rials,
		Currency:              "IRR",
		CallbackURL:           callback,
		ClientReferenceNumber: tx.OrderID,
		UserIdentifier:        cmp.Or(inv.Payer.ID, mobile),
		Description:           kit.Description(inv, g.cfg.Description),
		PayerMobileNumber:     mobile,
		PayerNationalCode:     inv.Payer.NationalCode,
	}
	if cards := inv.Payer.Cards; len(cards) == 1 {
		body.PayerCardNumber = cards[0]
	} else {
		body.PayerCardNumbers = cards
	}
	for _, o := range inv.Options {
		switch o := o.(type) {
		case Wage:
			if body.Wage, err = kit.Rials(gopay.Money(o)); err != nil {
				return nil, err
			}
		case CheckPayerMobile:
			body.CheckPayerMobileNumber = true
		default:
			return nil, kit.UnsupportedOption(o)
		}
	}
	var a struct {
		PurchaseID      kit.Text `json:"purchaseId"`
		PSPSwitchingURL string   `json:"pspSwitchingUrl"`
	}
	if _, err := g.call(ctx, http.MethodPost, "/purchases", body, &a); err != nil {
		return nil, err
	}
	if a.PurchaseID == "" || a.PSPSwitchingURL == "" {
		return nil, errors.New("the answer of the gateway has no purchase id or url")
	}
	tx.ID = a.PurchaseID.String()
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: a.PSPSwitchingURL}}, nil
}

// Verify confirms the payment. The callback has the parameter purchaseId.
// The receipt has the card of the payer if Jibit tells it.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "purchaseId", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var a struct {
		Status string `json:"status"`
	}
	if _, err := g.call(ctx, http.MethodGet, "/purchases/"+url.PathEscape(tx.ID)+"/verify", nil, &a); err != nil {
		return nil, err
	}
	var verified error
	switch a.Status {
	case "SUCCESSFUL":
	case "ALREADY_VERIFIED":
		verified = &kit.Refusal{Code: a.Status, Message: "the payment was verified before", Err: gopay.ErrAlreadyVerified}
	case "FAILED":
		return nil, &kit.Refusal{Code: a.Status, Message: "the payer did not pay", Err: gopay.ErrNotPaid}
	default:
		return nil, &kit.Refusal{Code: a.Status, Message: "the gateway did not verify the payment"}
	}
	tx.ReferenceID = tx.ID
	receipt := &gopay.Receipt{Transaction: tx}
	p, err := g.purchaseOf(ctx, tx.ID)
	if err != nil {
		return receipt, verified // the payment is verified all the same
	}
	if rials, _ := kit.Rials(tx.Amount); p.Amount != "" && p.Amount.String() != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	receipt.Card = p.PSPMaskedCardNumber
	receipt.Details = kit.Details(p.fields)
	return receipt, verified
}

type purchase struct {
	PurchaseID          kit.Text `json:"purchaseId"`
	Amount              kit.Text `json:"amount"`
	PSPMaskedCardNumber string   `json:"pspMaskedCardNumber"`
	fields              map[string]any
}

// purchaseOf returns the purchase that Jibit keeps.
func (g *Gateway) purchaseOf(ctx context.Context, id string) (*purchase, error) {
	var a struct {
		Elements []json.RawMessage `json:"elements"`
	}
	if _, err := g.call(ctx, http.MethodGet, "/purchases?"+url.Values{"purchaseId": {id}}.Encode(), nil, &a); err != nil {
		return nil, err
	}
	for _, raw := range a.Elements {
		var p purchase
		if json.Unmarshal(raw, &p) == nil && p.PurchaseID.String() == id {
			if err := kit.Decode(raw, &p.fields); err != nil {
				return nil, err
			}
			return &p, nil
		}
	}
	return nil, errors.New("the gateway has no such purchase")
}

// fetch gets a new access token, which Jibit keeps for a day.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	var a struct {
		AccessToken string `json:"accessToken"`
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, apiURL+"/tokens", nil, map[string]string{
		"apiKey": g.cfg.APIKey, "secretKey": g.cfg.SecretKey,
	})
	if err != nil {
		return "", 0, err
	}
	if err := refusal(resp); err != nil {
		return "", 0, err
	}
	if err := resp.Decode(&a); err != nil {
		return "", 0, err
	}
	if a.AccessToken == "" {
		return "", 0, errors.New("the gateway gave no access token")
	}
	return a.AccessToken, 24 * time.Hour, nil
}

type failure struct {
	Errors []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

// refusal returns the refusal of the gateway in the response, if it has
// one.
func refusal(resp *httpx.Response) *kit.Refusal {
	var f failure
	if err := resp.Decode(&f); (err != nil || len(f.Errors) == 0) && resp.OK() {
		return nil
	}
	if len(f.Errors) == 0 {
		return &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: resp.Text()}
	}
	messages := make([]string, len(f.Errors))
	for i, e := range f.Errors {
		messages[i] = cmp.Or(e.Message, e.Code)
	}
	return &kit.Refusal{Code: f.Errors[0].Code, Message: strings.Join(messages, ", ")}
}

// call calls the API with the access token, and fails with the refusal of
// the gateway if it answers with one. It renews the token once if the
// gateway refuses it.
func (g *Gateway) call(ctx context.Context, method, path string, body, v any) (map[string]any, error) {
	for try := 1; ; try++ {
		token, err := g.token.Get(ctx, g.fetch)
		if err != nil {
			return nil, err
		}
		header := http.Header{"Authorization": {"Bearer " + token}}
		var resp *httpx.Response
		if body == nil {
			resp, err = g.http.Do(ctx, method, apiURL+path, header, nil)
		} else {
			resp, err = g.http.JSON(ctx, method, apiURL+path, header, body)
		}
		if err != nil {
			return nil, err
		}
		if r := refusal(resp); r != nil {
			if (resp.Status == http.StatusUnauthorized || r.Code == "security.auth_required") && try == 1 {
				g.token.Forget(token)
				continue
			}
			return nil, r
		}
		var fields map[string]any
		if err := resp.Decode(v); err != nil {
			return nil, err
		}
		if err := resp.Decode(&fields); err != nil {
			return nil, err
		}
		return fields, nil
	}
}
