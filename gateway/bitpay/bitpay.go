// Package bitpay is the gateway of Bitpay, https://bitpay.ir.
package bitpay

import (
	"context"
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
const Name = "bitpay"

const (
	sendURL   = "https://bitpay.ir/payment/gateway-send"
	resultURL = "https://bitpay.ir/payment/gateway-result-second"
)

// Config configures the gateway.
type Config struct {
	APIToken    string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Bitpay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Bitpay.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIToken == "" {
		return nil, errors.New("bitpay: the config has no api token")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// Purchase registers the payment and sends the payer to the gateway. The
// factor id of Bitpay is the order id of the transaction.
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
	resp, err := g.http.Form(ctx, http.MethodPost, sendURL, nil, url.Values{
		"api":         {g.cfg.APIToken},
		"amount":      {strconv.FormatInt(rials, 10)},
		"redirect":    {callback},
		"factorId":    {tx.OrderID},
		"name":        {inv.Payer.Name},
		"email":       {inv.Payer.Email},
		"description": {inv.Description},
	})
	if err != nil {
		return nil, err
	}
	// Bitpay answers with the id of the payment, or with a negative code.
	answer := strings.TrimSpace(string(resp.Body))
	switch id, err := strconv.ParseInt(answer, 10, 64); {
	case err != nil:
		return nil, resp.Unexpected(err)
	case id <= 0:
		return nil, &kit.Refusal{Code: answer, Message: message(purchaseMessages, answer)}
	}
	tx.ID = answer
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodGet, URL: "https://bitpay.ir/payment/gateway-" + tx.ID + "-get",
	}}, nil
}

// Verify confirms the payment. The callback has the parameters trans_id
// and id_get. A payment verified before fails with gopay.ErrAlreadyVerified
// along with its receipt.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "id_get", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	transID := params.Get("trans_id")
	if transID == "" {
		return nil, fmt.Errorf("%w: the callback has no trans_id", gopay.ErrMissingData)
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.Form(ctx, http.MethodPost, resultURL, nil, url.Values{
		"api": {g.cfg.APIToken}, "id_get": {tx.ID}, "trans_id": {transID}, "json": {"1"},
	})
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	details := kit.Details(fields)
	var verifiedBefore error
	status := details["status"]
	switch status {
	case "1":
	case "11":
		verifiedBefore = &kit.Refusal{Code: status, Message: message(verifyMessages, status), Err: gopay.ErrAlreadyVerified}
	case "-4":
		return nil, &kit.Refusal{Code: status, Message: message(verifyMessages, status), Err: gopay.ErrNotPaid}
	default:
		return nil, &kit.Refusal{Code: status, Message: message(verifyMessages, status)}
	}
	// An answer of a payment verified before may not tell the amount.
	if amount, ok := details["amount"]; (ok || status == "1") && amount != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	if factorID := details["factorId"]; factorID != "" && factorID != tx.OrderID {
		return nil, &kit.Refusal{Message: "the payment is of another order", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = transID
	return &gopay.Receipt{Transaction: tx, Card: details["cardNum"], Details: details}, verifiedBefore
}

func message(messages map[string]string, code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"
}

var purchaseMessages = map[string]string{
	"-1": "Api ارسالی با نوع Api تعریف شده در bitpay سازگار نیست",
	"-2": "مقدار amount داده عددی نمی‌باشد و یا کمتر از ۱۰۰۰ ریال است",
	"-3": "مقدار redirect رشته null است",
	"-4": "درگاهی با اطلاعات ارسالی شما وجود ندارد و یا در حالت انتظار می‌باشد",
	"-5": "خطا در اتصال به درگاه، لطفا مجدد تلاش کنید",
}

var verifyMessages = map[string]string{
	"-1": "Api ارسالی با نوع Api تعریف شده در bitpay سازگار نیست",
	"-2": "tran_id ارسال شده، داده عددی نمی‌باشد",
	"-3": "id_get ارسال شده، داده عددی نمی‌باشد",
	"-4": "چنین تراکنشی در پایگاه داده وجود ندارد و یا موفقیت آمیز نبوده است",
	"11": "تراکنش از قبل وریفای شده است",
}
