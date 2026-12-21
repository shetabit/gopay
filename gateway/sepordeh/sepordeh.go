// Package sepordeh is the gateway of Sepordeh, https://sepordeh.com.
package sepordeh

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "sepordeh"

const (
	addURL    = "https://sepordeh.com/merchant/invoices/add"
	verifyURL = "https://sepordeh.com/merchant/invoices/verify"
	payURL    = "https://sepordeh.com/merchant/invoices/pay/"
)

// Config configures the gateway.
type Config struct {
	MerchantID  string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using sepordeh"
	Direct      bool   // sends the payer straight to the bank
	HTTPClient  *http.Client
}

// Gateway is the gateway of Sepordeh.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Sepordeh.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("sepordeh: the config has no merchant id")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using sepordeh"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call posts the form, and returns the information of the answer. It fails
// with the refusal of the gateway unless the status of the answer is 200.
func (g *Gateway) call(ctx context.Context, url string, form url.Values) (map[string]any, error) {
	form.Set("merchant", g.cfg.MerchantID)
	resp, err := g.http.Form(ctx, http.MethodPost, url, nil, form)
	if err != nil {
		return nil, err
	}
	var a struct {
		Status      kit.Text        `json:"status"`
		Message     string          `json:"message"`
		Information json.RawMessage `json:"information"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Status != "200" {
		code := a.Status.String()
		return nil, &kit.Refusal{Code: code, Message: cmp.Or(a.Message, messages[code], "خطای ناشناخته ای در درگاه پرداخت رخ داده است")}
	}
	var information map[string]any
	if err := kit.Decode(a.Information, &information); err != nil || information == nil {
		return nil, resp.Unexpected(errors.New("the answer has no information"))
	}
	return information, nil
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
	tomans, err := kit.Tomans(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	form := url.Values{
		"amount":      {strconv.FormatInt(tomans, 10)},
		"orderId":     {tx.OrderID},
		"callback":    {callback},
		"description": {kit.Description(inv, g.cfg.Description)},
	}
	if inv.Payer.Mobile != "" {
		form.Set("phone", kit.Mobile(inv.Payer.Mobile))
	}
	information, err := g.call(ctx, addURL, form)
	if err != nil {
		return nil, err
	}
	if tx.ID = kit.Details(information)["invoice_id"]; tx.ID == "" {
		return nil, errors.New("the answer of the gateway has no invoice id")
	}
	pay := payURL + "id:" + url.PathEscape(tx.ID)
	if g.cfg.Direct {
		pay = payURL + "automatic:true/id:" + url.PathEscape(tx.ID)
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: pay}}, nil
}

// Verify confirms the payment. The callback has the parameters authority
// and orderId.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "authority", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.SameID(params, "orderId", tx.OrderID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	information, err := g.call(ctx, verifyURL, url.Values{"authority": {tx.ID}})
	if err != nil {
		return nil, err
	}
	details := kit.Details(information)
	if amount, err := strconv.ParseInt(details["amount"], 10, 64); err == nil && amount != tomans {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = details["invoice_id"]
	details["orderId"] = tx.OrderID
	return &gopay.Receipt{Transaction: tx, Card: details["card"], Details: details}, nil
}

var messages = map[string]string{
	"400": "مشکلی در ارسال درخواست وجود دارد",
	"401": "عدم دسترسی",
	"403": "دسترسی غیر مجاز",
	"404": "آیتم درخواستی مورد نظر موجود نمی باشد",
	"500": "مشکلی در سرور درگاه پرداخت رخ داده است",
	"503": "سرور درگاه پرداخت در حال حاضر قادر به پاسخگویی نمی باشد",
}
