// Package sepehr is the gateway of Sepehr, the payment company of Bank
// Saderat, https://sepehrpay.com.
package sepehr

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "sepehr"

const (
	tokenURL  = "https://sepehr.shaparak.ir:8081/V1/PeymentApi/GetToken"
	adviceURL = "https://sepehr.shaparak.ir:8081/V1/PeymentApi/Advice"
	payURL    = "https://sepehr.shaparak.ir:8080/Pay"
)

// Config configures the gateway.
type Config struct {
	TerminalID  string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Sepehr.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Sepehr.
func New(cfg Config) (*Gateway, error) {
	if cfg.TerminalID == "" {
		return nil, errors.New("sepehr: the config has no terminal id")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Purchase registers the payment and sends the payer to the gateway. The
// invoice id of Sepehr is the order id of the transaction.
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
	form := url.Values{
		"Amount":      {strconv.FormatInt(rials, 10)},
		"callbackURL": {callback},
		"InvoiceID":   {tx.OrderID},
		"TerminalID":  {g.cfg.TerminalID},
		"Payload":     {""},
	}
	if inv.Payer.Mobile != "" {
		form.Set("CellNumber", kit.Mobile(inv.Payer.Mobile))
	}
	resp, err := g.http.Form(ctx, http.MethodPost, tokenURL, nil, form)
	if err != nil {
		return nil, err
	}
	var a struct {
		Status      kit.Text `json:"Status"`
		AccessToken string   `json:"Accesstoken"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	switch code := a.Status.String(); {
	case code != "0":
		return nil, &kit.Refusal{Code: code, Message: message(apiMessages, code, "")}
	case a.AccessToken == "":
		return nil, &kit.Refusal{Code: code, Message: "the gateway gave no token"}
	}
	tx.ID = a.AccessToken
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodPost,
		URL:    payURL,
		Fields: map[string]string{"token": tx.ID, "terminalID": g.cfg.TerminalID},
	}}, nil
}

// Verify advises the payment, which confirms it. The callback has the
// parameters respcode, digitalreceipt and rrn; its invoice id and its
// amount, when it has them, must be those of the transaction. A payment
// advised before fails with gopay.ErrAlreadyVerified along with its
// receipt.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if code := params.Get("respcode"); code != "0" {
		return nil, &kit.Refusal{Code: code, Message: message(callbackMessages, code, params.Get("respmsg")), Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "invoiceid", tx.OrderID); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	if amount, err := strconv.ParseInt(params.Get("amount"), 10, 64); err == nil && amount != rials {
		return nil, &kit.Refusal{Message: "مبلغ واریز با قیمت محصول برابر نیست", Err: gopay.ErrMismatch}
	}
	digitalReceipt := params.Get("digitalreceipt")
	if digitalReceipt == "" {
		return nil, fmt.Errorf("%w: the callback has no digitalreceipt", gopay.ErrMissingData)
	}
	resp, err := g.http.Form(ctx, http.MethodPost, adviceURL, nil, url.Values{"digitalreceipt": {digitalReceipt}, "Tid": {g.cfg.TerminalID}})
	if err != nil {
		return nil, err
	}
	var a struct {
		Status   string   `json:"Status"`
		ReturnID kit.Text `json:"ReturnId"`
		Message  string   `json:"Message"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Status != "Ok" && a.Status != "Duplicate" {
		code := a.ReturnID.String()
		return nil, &kit.Refusal{Code: code, Message: message(apiMessages, code, a.Message)}
	}
	// The return id of an advice is the amount paid.
	if a.ReturnID.String() != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Message: "مبلغ واریز با قیمت محصول برابر نیست", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = params.Get("rrn")
	details := kit.Params(params, "respcode", "respmsg", "invoiceid", "amount", "terminalid", "tracenumber", "rrn",
		"datePaid", "digitalreceipt", "issuerbank", "cardnumber", "payload")
	receipt := &gopay.Receipt{Transaction: tx, Card: params.Get("cardnumber"), Details: details}
	if a.Status == "Duplicate" {
		return receipt, &kit.Refusal{Message: "the payment was advised before", Err: gopay.ErrAlreadyVerified}
	}
	return receipt, nil
}

func message(messages map[string]string, code, fallback string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return cmp.Or(fallback, "خطای ناشناخته ای رخ داده است.")
}

// apiMessages are the messages of the codes of the API.
var apiMessages = map[string]string{
	"-1": "تراکنش پیدا نشد.",
	"-2": "عدم تطابق ip و یا بسته بودن port 8081",
	"-3": "خطای عمومی (Total Error) – خطای Exceptionها",
	"-4": "امکان انجام درخواست برای این تراکنش وجود ندارد.",
	"-5": "آدرس ip نامعتبر می‌باشد.",
	"-6": "عدم فعال بودن سرویس برگشت تراکنش برای پذیرنده",
}

// callbackMessages are the messages of the codes of the callback.
var callbackMessages = map[string]string{
	"-1": "تراکنش توسط خریدار کنسل شده است.",
	"-2": "زمان انجام تراکنش برای کاربر به پایان رسیده است.",
	"-3": "خطای عمومی (Total Error) – خطای Exceptionها",
	"-4": "امکان انجام درخواست برای این تراکنش وجود ندارد.",
	"-5": "آدرس ip نامعتبر می‌باشد.",
	"-6": "عدم فعال بودن سرویس برگشت تراکنش برای پذیرنده",
}
