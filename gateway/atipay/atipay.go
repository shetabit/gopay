// Package atipay is the gateway of Atipay, https://atipay.net.
package atipay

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
const Name = "atipay"

const (
	tokenURL  = "https://mipg.atipay.net/v1/get-token"
	payURL    = "https://mipg.atipay.net/v1/redirect-to-gateway"
	verifyURL = "https://mipg.atipay.net/v1/verify-payment"
)

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Atipay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Atipay.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("atipay: the config has no api key")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type tokenRequest struct {
	APIKey        string  `json:"apiKey"`
	RedirectURL   string  `json:"redirectUrl"`
	InvoiceNumber string  `json:"invoiceNumber"`
	Amount        int64   `json:"amount"`
	CellNumber    *string `json:"cellNumber"` // null without a mobile
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice number of Atipay is the order id of the transaction.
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
	request := tokenRequest{APIKey: g.cfg.APIKey, RedirectURL: callback, InvoiceNumber: tx.OrderID, Amount: rials}
	if inv.Payer.Mobile != "" {
		mobile := kit.Mobile(inv.Payer.Mobile)
		request.CellNumber = &mobile
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, tokenURL, nil, request)
	if err != nil {
		return nil, err
	}
	var a struct {
		Status           kit.Text `json:"status"`
		Token            string   `json:"token"`
		ErrorDescription string   `json:"errorDescription"`
		FaMessage        string   `json:"faMessage"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	switch {
	case a.Status != "1":
		return nil, &kit.Refusal{Code: a.Status.String(), Message: cmp.Or(a.ErrorDescription, a.FaMessage, "خطا در دریافت توکن پرداخت")}
	case a.Token == "":
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"token": tx.ID}},
	}, nil
}

// Verify confirms the payment, whose amount must be that of the
// transaction. The callback has the parameters state, reservationNumber
// and referenceNumber.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if state := params.Get("state"); state != "OK" {
		return nil, &kit.Refusal{Code: state, Message: stateMessage(state), Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "reservationNumber", tx.OrderID); err != nil {
		return nil, err
	}
	tx.ReferenceID = params.Get("referenceNumber")
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the callback has no referenceNumber", gopay.ErrMissingData)
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, verifyURL, nil, map[string]string{"apiKey": g.cfg.APIKey, "referenceNumber": tx.ReferenceID})
	if err != nil {
		return nil, err
	}
	var a struct {
		Amount kit.Text `json:"amount"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	switch a.Amount.String() {
	case strconv.FormatInt(rials, 10):
	case "", "0":
		return nil, &kit.Refusal{Message: "خطا در تایید اطلاعات پرداخت. در صورتیکه مبلغی از شما کسر شده باشد، برگشت داده می شود."}
	default:
		return nil, &kit.Refusal{Message: "خطا در تایید مبلغ پرداخت.در صورتیکه مبلغی از شما کسر شده باشد، برگشت داده می شود.", Err: gopay.ErrMismatch}
	}
	details := kit.Params(params, "state", "status", "reservationNumber", "referenceNumber", "terminalId", "traceNumber", "maskedPan", "rrn")
	return &gopay.Receipt{Transaction: tx, Card: params.Get("maskedPan"), Details: details}, nil
}

func stateMessage(state string) string {
	switch state {
	case "CanceledByUser":
		return "پرداخت توسط شما لغو شده است."
	case "Failed":
		return "پرداخت انجام نشد."
	case "SessionIsNull":
		return "کاربر در بازه زمانی تعیین شده پاسخی ارسال نکرده است"
	case "InvalidParameters":
		return "پارامترهای ارسالی نامعتبر است"
	case "MerchantIpAddressIsInvalid":
		return "آدرس سرور پذیرنده نامعتبر است"
	case "TokenNotFound":
		return "توکن ارسال شده یافت نشد"
	case "TokenRequired":
		return "با این شماره ترمینال فقط تراکنش های توکنی قابل پرداخت هستند"
	case "TerminalNotFound":
		return "شماره ترمینال ارسال شده یافت نشد"
	case "":
		return "خطای نامشخص در پرداخت. در صورتیکه مبلغی از شما کسر شده باشد، برگشت داده می شود."
	}
	return "خطای نامشخص در عملیات پرداخت"
}
