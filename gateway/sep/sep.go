// Package sep is the gateway of Saman Electronic Payment, https://sep.ir,
// through its REST API, which Saderat and Keshavarzi banks use.
package sep

import (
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
const Name = "sep"

const (
	tokenURL   = "https://sep.shaparak.ir/onlinepg/onlinepg"
	payURL     = "https://sep.shaparak.ir/OnlinePG/OnlinePG"
	verifyURL  = "https://sep.shaparak.ir/verifyTxnRandomSessionkey/ipg/VerifyTransaction"
	reverseURL = "https://sep.shaparak.ir/verifyTxnRandomSessionkey/ipg/ReverseTransaction"
)

// Config configures the gateway.
type Config struct {
	TerminalID  string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// ResNums is the option of up to four reservation numbers of your own,
// ResNum1 to ResNum4 of SEP.
type ResNums [4]string

// Gateway returns the name of the gateway that takes the option.
func (ResNums) Gateway() string { return Name }

// Gateway is the gateway of SEP.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of SEP.
func New(cfg Config) (*Gateway, error) {
	if cfg.TerminalID == "" {
		return nil, errors.New("sep: the config has no terminal id")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type tokenRequest struct {
	Action      string `json:"action"`
	TerminalID  string `json:"TerminalId"`
	Amount      int64  `json:"Amount"`
	ResNum      string `json:"ResNum"`
	RedirectURL string `json:"RedirectUrl"`
	CellNumber  string `json:"CellNumber"`
	ResNum1     string `json:"ResNum1"`
	ResNum2     string `json:"ResNum2"`
	ResNum3     string `json:"ResNum3"`
	ResNum4     string `json:"ResNum4"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice takes the ResNums option.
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
	var resNums ResNums
	for _, o := range inv.Options {
		r, ok := o.(ResNums)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		resNums = r
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	resp, err := g.http.JSON(ctx, http.MethodPost, tokenURL, nil, tokenRequest{
		Action:      "token",
		TerminalID:  g.cfg.TerminalID,
		Amount:      rials,
		ResNum:      tx.OrderID,
		RedirectURL: callback,
		CellNumber:  kit.Mobile(inv.Payer.Mobile),
		ResNum1:     resNums[0],
		ResNum2:     resNums[1],
		ResNum3:     resNums[2],
		ResNum4:     resNums[3],
	})
	if err != nil {
		return nil, err
	}
	var a struct {
		Status    kit.Text `json:"status"`
		Token     string   `json:"token"`
		ErrorCode kit.Text `json:"errorCode"`
	}
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if !resp.OK() || a.Status != "1" {
		return nil, &kit.Refusal{Code: a.ErrorCode.String(), Message: message(purchaseMessages, a.ErrorCode.String())}
	}
	if a.Token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	page := payURL
	if u, err := url.Parse(resp.Header.Get("X-IPG-Url")); err == nil && u.Scheme == "https" && u.Host != "" {
		page = u.String()
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: page, Fields: map[string]string{"Token": tx.ID, "GetMethod": "false"}},
	}, nil
}

type answer struct {
	ResultCode        kit.Text `json:"ResultCode"`
	TransactionDetail map[string]any
}

// Verify confirms the payment. The callback has the parameters Status,
// Token and RefNum.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if status := params.Get("Status"); status != "2" {
		return nil, &kit.Refusal{Code: status, Message: message(purchaseMessages, status), Err: gopay.ErrNotPaid}
	}
	if params.Get("Token") != tx.ID || tx.ID == "" {
		return nil, &kit.Refusal{Code: "-108", Message: message(verifyMessages, "-108"), Err: gopay.ErrMismatch}
	}
	refNum := params.Get("RefNum")
	if refNum == "" {
		return nil, fmt.Errorf("%w: the callback has no RefNum", gopay.ErrMissingData)
	}
	tx.ReferenceID = refNum
	receipt, err := g.call(ctx, verifyURL, tx)
	if err != nil && !errors.Is(err, gopay.ErrAlreadyVerified) {
		return nil, err
	}
	rials, _ := kit.Rials(tx.Amount)
	if receipt.Details["AffectiveAmount"] != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Code: "-107", Message: message(verifyMessages, "-107"), Err: gopay.ErrMismatch}
	}
	return receipt, err
}

// Refund reverses the verified payment, which needs its ReferenceID: SEP
// gives the payer back its whole amount.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the transaction has no RefNum", gopay.ErrMissingData)
	}
	return g.call(ctx, reverseURL, tx)
}

// call posts the RefNum of the payment to the gateway, and returns the
// receipt of the transaction it tells. It fails with the refusal of the
// gateway unless the result code is 0, and returns the receipt along with
// gopay.ErrAlreadyVerified for 2, a repeated request.
func (g *Gateway) call(ctx context.Context, endpoint string, tx gopay.Transaction) (*gopay.Receipt, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, map[string]string{
		"RefNum": tx.ReferenceID, "TerminalNumber": g.cfg.TerminalID,
	})
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	code := a.ResultCode.String()
	receipt := &gopay.Receipt{Transaction: tx, Details: kit.Details(a.TransactionDetail)}
	if receipt.Details != nil {
		receipt.Card = receipt.Details["MaskedPan"]
	}
	switch {
	case !resp.OK():
		return nil, &kit.Refusal{Code: strconv.Itoa(resp.Status), Message: resp.Text()}
	case code == "0":
		return receipt, nil
	case code == "2" && receipt.Details != nil:
		return receipt, &kit.Refusal{Code: code, Message: message(verifyMessages, code), Err: gopay.ErrAlreadyVerified}
	case code == "-2" || code == "-6" || code == "5":
		return nil, &kit.Refusal{Code: code, Message: message(verifyMessages, code), Err: gopay.ErrNotPaid}
	}
	return nil, &kit.Refusal{Code: code, Message: message(verifyMessages, code)}
}

func message(messages map[string]string, code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

// purchaseMessages are the messages of the statuses of payments.
var purchaseMessages = map[string]string{
	"1":  " تراکنش توسط خریدار لغو شده است.",
	"2":  "پرداخت با موفقیت انجام شد.",
	"3":  "پرداخت انجام نشد.",
	"4":  "کاربر در بازه زمانی تعیین شده پاسخی ارسال نکرده است.",
	"5":  "پارامترهای ارسالی نامعتبر است.",
	"8":  "آدرس سرور پذیرنده نامعتبر است.",
	"9":  "رمز کارت 3 مرتبه اشتباه وارد شده است در نتیجه کارت غیر فعال خواهد شد.",
	"10": "توکن ارسال شده یافت نشد.",
	"11": "با این شماره ترمینال فقط تراکنش های توکنی قابل پرداخت هستند.",
	"12": "شماره ترمینال ارسال شده یافت نشد.",
	"21": "محدودیت های مدل چند حسابی رعایت نشده است.",
}

// verifyMessages are the messages of the result codes of verifications.
var verifyMessages = map[string]string{
	"-2":   " تراکنش یافت نشد.",
	"-6":   "بیش از 30 دقیقه از زمان اجرای تراکنش گذشته است.",
	"2":    "درخواست تکراری می باشد.",
	"5":    "تراکنش برگشت خورده می باشد.",
	"-104": "ترمینال ارسالی غیرفعال می باشد.",
	"-105": "ترمینال ارسالی در سیستم موجود نمی باشد.",
	"-106": "آدرس آی پی درخواستی غیر مجاز می باشد.",
	"-107": "مبلغ برگشتی با مبلغ فاکتور همخوانی ندارد.",
	"-108": "اطلاعات پرداخت با فاکتور همخوانی ندارد.",
}
