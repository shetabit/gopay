// Package behpardakht is the gateway of Behpardakht Mellat,
// https://behpardakht.com, through its SOAP service.
package behpardakht

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/soap"
)

// Name is the name of the gateway.
const Name = "behpardakht"

const (
	serviceURL = "https://bpm.shaparak.ir/pgwchannel/services/pgw"
	payURL     = "https://bpm.shaparak.ir/pgwchannel/startpay.mellat"
	namespace  = "http://interfaces.core.sw.bps.com/"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	TerminalID  string
	Username    string
	Password    string
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the additional data of invoices without a description; empty means "payment using behpardakht"
	HTTPClient  *http.Client
}

// Shares is the option to pay the amount of the invoice into several
// accounts, as a cumulative dynamic payment of Mellat. The shares must add
// up to the amount.
type Shares []Share

// Gateway returns the name of the gateway that takes the option.
func (Shares) Gateway() string { return Name }

// Share is the part of a payment that goes into an account.
type Share struct {
	IBAN   string
	Amount gopay.Money
	PayID  string // the deposit id of the share; empty means 0
}

// Gateway is the gateway of Behpardakht Mellat.
type Gateway struct {
	cfg  Config
	http httpx.Client
	now  func() time.Time
}

// New returns the gateway of Behpardakht Mellat.
func New(cfg Config) (*Gateway, error) {
	if cfg.TerminalID == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("behpardakht: the config needs a terminal id, a username and a password")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using behpardakht"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

func (g *Gateway) credentials(orderID string) []soap.Param {
	return []soap.Param{
		{Name: "terminalId", Value: g.cfg.TerminalID},
		{Name: "userName", Value: g.cfg.Username},
		{Name: "userPassword", Value: g.cfg.Password},
		{Name: "orderId", Value: orderID},
	}
}

// call calls the operation, and returns its result.
func (g *Gateway) call(ctx context.Context, operation string, params []soap.Param) (string, error) {
	answer, err := soap.Call(ctx, g.http, serviceURL, "", soap.Request{Namespace: namespace, Operation: operation, Params: params})
	if err != nil {
		return "", err
	}
	return answer.Get("return"), nil
}

func additionalData(shares Shares, amount gopay.Money) (string, error) {
	var total int64
	var b strings.Builder
	for _, s := range shares {
		rials, err := kit.Rials(s.Amount)
		if err != nil {
			return "", err
		}
		total += rials
		fmt.Fprintf(&b, "%s,%d,%s;", s.IBAN, rials, cmp.Or(s.PayID, "0"))
	}
	if rials, _ := kit.Rials(amount); total != rials {
		return "", fmt.Errorf("%w: the shares add up to %d rials, not to the amount %d", gopay.ErrInvalidAmount, total, rials)
	}
	return b.String(), nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// order id of Mellat is the order id of the transaction as a number. The
// invoice takes the Shares option.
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
	operation, data := "bpPayRequest", kit.Description(inv, g.cfg.Description)
	for _, o := range inv.Options {
		shares, ok := o.(Shares)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		if data, err = additionalData(shares, inv.Amount); err != nil {
			return nil, err
		}
		operation = "bpCumulativeDynamicPayRequest"
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	now := g.now().In(kit.Tehran)
	params := append(g.credentials(strconv.FormatInt(kit.NumericID(tx.OrderID), 10)),
		soap.Param{Name: "amount", Value: strconv.FormatInt(rials, 10)},
		soap.Param{Name: "localDate", Value: now.Format("20060102")},
		soap.Param{Name: "localTime", Value: now.Format("150405")},
		soap.Param{Name: "additionalData", Value: data},
		soap.Param{Name: "callBackUrl", Value: callback},
	)
	if operation == "bpPayRequest" {
		payerID := "0"
		if _, err := strconv.ParseInt(inv.Payer.ID, 10, 64); err == nil {
			payerID = inv.Payer.ID
		}
		params = append(params, soap.Param{Name: "payerId", Value: payerID})
	}
	result, err := g.call(ctx, operation, params)
	if err != nil {
		return nil, err
	}
	code, refID, _ := strings.Cut(result, ",")
	if code != "0" || refID == "" {
		return nil, &kit.Refusal{Code: code, Message: message(code)}
	}
	tx.ID = refID
	fields := map[string]string{"RefId": refID}
	if inv.Payer.Mobile != "" {
		fields["MobileNo"] = kit.InternationalMobile(inv.Payer.Mobile)
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: fields}}, nil
}

// Verify confirms the payment and settles it, and reverses it if either
// fails. The callback has the parameters RefId, ResCode, SaleOrderId and
// SaleReferenceId. A payment verified before is settled if it is not yet,
// and fails with gopay.ErrAlreadyVerified along with its receipt.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "RefId", tx.ID); err != nil {
		return nil, err
	}
	if code := params.Get("ResCode"); code != "0" {
		return nil, &kit.Refusal{Code: code, Message: message(code), Err: gopay.ErrNotPaid}
	}
	orderID := strconv.FormatInt(kit.NumericID(tx.OrderID), 10)
	if params.Get("SaleOrderId") != orderID {
		return nil, &kit.Refusal{Message: "the callback is of another order", Err: gopay.ErrMismatch}
	}
	saleReferenceID := params.Get("SaleReferenceId")
	if saleReferenceID == "" {
		return nil, fmt.Errorf("%w: the callback has no SaleReferenceId", gopay.ErrMissingData)
	}
	operation := append(g.credentials(orderID),
		soap.Param{Name: "saleOrderId", Value: orderID},
		soap.Param{Name: "saleReferenceId", Value: saleReferenceID},
	)
	var verifiedBefore error
	switch code, err := g.call(ctx, "bpVerifyRequest", operation); {
	case err != nil:
		return nil, err
	case code == "43":
		verifiedBefore = &kit.Refusal{Code: code, Message: message(code), Err: gopay.ErrAlreadyVerified}
	case code != "0":
		g.reverse(ctx, operation)
		return nil, &kit.Refusal{Code: code, Message: message(code)}
	}
	switch code, err := g.call(ctx, "bpSettleRequest", operation); {
	case err != nil:
		return nil, err
	case code == "48":
		return nil, &kit.Refusal{Code: code, Message: message(code), Err: gopay.ErrNotPaid}
	case code != "0" && code != "45":
		g.reverse(ctx, operation)
		return nil, &kit.Refusal{Code: code, Message: message(code)}
	}
	tx.ReferenceID = saleReferenceID
	details := kit.Params(params, "RefId", "ResCode", "SaleOrderId", "SaleReferenceId", "CardHolderPan", "CardHolderInfo", "FinalAmount")
	return &gopay.Receipt{Transaction: tx, Card: params.Get("CardHolderPan"), Details: details}, verifiedBefore
}

// reverse gives the payer the money back, as well as Mellat can: its
// failure leaves Mellat to reverse the payment, which it does for payments
// it does not settle.
func (g *Gateway) reverse(ctx context.Context, operation []soap.Param) {
	_, _ = g.call(ctx, "bpReversalRequest", operation)
}

func message(code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته رخ داده است."
}

var messages = map[string]string{
	"0":   "تراکنش با موفقیت انجام شد",
	"11":  "شماره کارت نامعتبر است",
	"12":  "موجودی کافی نیست",
	"13":  "رمز نادرست است",
	"14":  "تعداد دفعات وارد کردن رمز بیش از حد مجاز است",
	"15":  "کارت نامعتبر است",
	"16":  "دفعات برداشت وجه بیش از حد مجاز است",
	"17":  "کاربر از انجام تراکنش منصرف شده است",
	"18":  "تاریخ انقضای کارت گذشته است",
	"19":  "مبلغ برداشت وجه بیش از حد مجاز است",
	"111": "صادر کننده کارت نامعتبر است",
	"112": "خطای سوییچ صادر کننده کارت",
	"113": "پاسخی از صادر کننده کارت دریافت نشد",
	"114": "دارنده کارت مجاز به انجام این تراکنش نیست",
	"21":  "پذیرنده نامعتبر است",
	"23":  "خطای امنیتی رخ داده است",
	"24":  "اطلاعات کاربری پذیرنده نامعتبر است",
	"25":  "مبلغ نامعتبر است",
	"31":  "پاسخ نامعتبر است",
	"32":  "فرمت اطلاعات وارد شده صحیح نمی‌باشد",
	"33":  "حساب نامعتبر است",
	"34":  "خطای سیستمی",
	"35":  "تاریخ نامعتبر است",
	"41":  "شماره درخواست تکراری است",
	"42":  "تراکنش Sale یافت نشد",
	"43":  "قبلا درخواست Verify داده شده است",
	"44":  "درخواست Verify یافت نشد",
	"45":  "تراکنش Settle شده است",
	"46":  "تراکنش Settle نشده است",
	"47":  "تراکنش Settle یافت نشد",
	"48":  "تراکنش Reverse شده است",
	"412": "شناسه قبض نادرست است",
	"413": "شناسه پرداخت نادرست است",
	"414": "سازمان صادر کننده قبض نامعتبر است",
	"415": "زمان جلسه کاری به پایان رسیده است",
	"416": "خطا در ثبت اطلاعات",
	"417": "شناسه پرداخت کننده نامعتبر است",
	"418": "اشکال در تعریف اطلاعات مشتری",
	"419": "تعداد دفعات ورود اطلاعات از حد مجاز گذشته است",
	"421": "IP نامعتبر است",
	"51":  "تراکنش تکراری است",
	"54":  "تراکنش مرجع موجود نیست",
	"55":  "تراکنش نامعتبر است",
	"61":  "خطا در واریز",
	"62":  "مسیر بازگشت به سایت در دامنه ثبت شده برای پذیرنده قرار ندارد",
	"98":  "سقف استفاده از رمز ایستا به پایان رسیده است",
}
