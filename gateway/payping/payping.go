// Package payping is the gateway of PayPing, https://payping.ir, through its
// API v3.
package payping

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

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "payping"

const (
	payURL    = "https://api.payping.ir/v3/pay/"
	startURL  = "https://api.payping.ir/v3/pay/start/"
	verifyURL = "https://api.payping.ir/v3/pay/verify/"
)

// Config configures the gateway.
type Config struct {
	Token       string // required: the token of the API of PayPing
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using payping"
	HTTPClient  *http.Client
}

// Gateway is the gateway of PayPing.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of PayPing.
func New(cfg Config) (*Gateway, error) {
	if cfg.Token == "" {
		return nil, errors.New("payping: the config has no token")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using payping"
	}
	header := http.Header{"Authorization": {"Bearer " + cfg.Token}, "Accept": {"application/json"}}
	return &Gateway{cfg: cfg, header: header, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type payRequest struct {
	Amount        int64  `json:"amount"`
	ReturnURL     string `json:"returnUrl"`
	PayerIdentity string `json:"payerIdentity,omitempty"`
	PayerName     string `json:"payerName,omitempty"`
	Description   string `json:"description"`
	ClientRefID   string `json:"clientRefId"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// payer is identified by the mobile number, else by the email address.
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
	var a struct {
		PaymentCode string `json:"paymentCode"`
	}
	if _, err := g.call(ctx, payURL, payRequest{
		Amount:        tomans,
		ReturnURL:     callback,
		PayerIdentity: cmp.Or(kit.Mobile(inv.Payer.Mobile), inv.Payer.Email),
		PayerName:     inv.Payer.Name,
		Description:   kit.Description(inv, g.cfg.Description),
		ClientRefID:   tx.OrderID,
	}, &a); err != nil {
		return nil, err
	}
	if tx.ID = a.PaymentCode; tx.ID == "" {
		return nil, errors.New("the answer of the gateway has no payment code")
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: startURL + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	PaymentRefID any    `json:"paymentRefId"`
	PaymentCode  string `json:"paymentCode"`
	Amount       int64  `json:"amount"`
}

// Verify confirms the payment. The callback has the parameter data, the
// payment in JSON, or the older refid. It fails with gopay.ErrPending while
// PayPing still processes the verification: try again later.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	var data struct {
		PaymentRefID kit.Text `json:"paymentRefId"`
		PaymentCode  kit.Text `json:"paymentCode"`
	}
	if raw := params.Get("data"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &data); err != nil {
			return nil, fmt.Errorf("%w: the data of the callback is not valid: %v", gopay.ErrMissingData, err)
		}
	} else {
		data.PaymentRefID = kit.Text(params.Get("refid"))
	}
	if data.PaymentRefID == "" {
		return nil, fmt.Errorf("%w: the callback has no payment reference", gopay.ErrMissingData)
	}
	if data.PaymentCode != "" && data.PaymentCode.String() != tx.ID {
		return nil, &kit.Refusal{Message: "the callback is of another payment", Err: gopay.ErrMismatch}
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	var refID any = data.PaymentRefID.String()
	if _, err := strconv.ParseInt(data.PaymentRefID.String(), 10, 64); err == nil {
		refID = json.Number(data.PaymentRefID)
	}
	var a struct {
		Amount     kit.Text `json:"amount"`
		CardNumber string   `json:"cardNumber"`
	}
	fields, err := g.call(ctx, verifyURL, verifyRequest{PaymentRefID: refID, PaymentCode: tx.ID, Amount: tomans}, &a)
	if err != nil {
		return nil, err
	}
	if a.Amount != "" && a.Amount.String() != strconv.FormatInt(tomans, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = data.PaymentRefID.String()
	return &gopay.Receipt{Transaction: tx, Card: a.CardNumber, Details: kit.Details(fields)}, nil
}

type failure struct {
	MetaData struct {
		Code   kit.Text `json:"code"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	} `json:"metaData"`
	Detail string `json:"detail"`
}

var statusMessages = map[int]string{
	400: "مشکلی در ارسال درخواست وجود دارد",
	401: "عدم دسترسی",
	403: "دسترسی غیر مجاز",
	404: "آیتم درخواستی مورد نظر موجود نمی باشد",
	500: "مشکلی در سرور درگاه پرداخت رخ داده است",
	503: "سرور درگاه پرداخت در حال حاضر قادر به پاسخگویی نمی باشد",
}

// call posts to the gateway, and fails with its refusal unless it answers
// with 200 OK.
func (g *Gateway) call(ctx context.Context, endpoint string, body, v any) (map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, g.header, body)
	if err != nil {
		return nil, err
	}
	switch resp.Status {
	case http.StatusOK:
		var fields map[string]any
		if err := resp.Decode(v); err != nil {
			return nil, err
		}
		if err := resp.Decode(&fields); err != nil {
			return nil, err
		}
		return fields, nil
	case http.StatusAccepted, http.StatusBadGateway:
		return nil, &kit.Refusal{
			Code:    strconv.Itoa(resp.Status),
			Message: "عملیات تایید تراکنش در حال پردازش است. لطفا مجددا تلاش نمایید.",
			Err:     gopay.ErrPending,
		}
	}
	var f failure
	_ = resp.Decode(&f) // the gateway may answer with an error page
	messages := make([]string, 0, len(f.MetaData.Errors))
	for _, e := range f.MetaData.Errors {
		if m := strings.TrimSpace(e.Message); m != "" {
			messages = append(messages, m)
		}
	}
	message := cmp.Or(strings.Join(messages, " | "), strings.TrimSpace(f.Detail), statusMessages[resp.Status],
		"خطای ناشناخته ای در درگاه پرداخت رخ داده است")
	refusal := &kit.Refusal{Code: cmp.Or(f.MetaData.Code.String(), strconv.Itoa(resp.Status)), Message: message}
	if resp.Status == http.StatusConflict && refusal.Code == "110" {
		refusal.Err = gopay.ErrAlreadyVerified
	}
	return nil, refusal
}
