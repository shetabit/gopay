// Package panapal is the gateway of Panapal (Paanapardakht), https://paanapardakht.com.
//
// It takes payments in whole tomans.
package panapal

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "panapal"

// baseURL is the address of the web service of Panapal (Paanapardakht).
const baseURL = "https://paanapardakht.com"

// Config configures the gateway.
type Config struct {
	MerchantID  string       // required
	CallbackURL string       // where the gateway sends the payer back to, unless the invoice has its own
	Description string       // the description of invoices without one
	HTTPClient  *http.Client // nil means a client that gives up after 30 seconds
}

// Gateway is the gateway of Panapal (Paanapardakht).
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Panapal (Paanapardakht).
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" {
		return nil, errors.New("panapal: the config has no merchant id")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type purchaseRequest struct {
	MerchantID  string `json:"MerchantID"`
	Amount      int64  `json:"Amount"`
	InvoiceID   string `json:"InvoiceID"`
	Description string `json:"Description"`
	FullName    string `json:"FullName"`
	Email       string `json:"Email"`
	Mobile      string `json:"Mobile"`
	CallbackURL string `json:"CallbackURL"`
}

type answer struct {
	Status         kit.Text `json:"Status"`
	Message        string   `json:"Message"`
	Authority      string   `json:"Authority"`
	RefID          kit.Text `json:"RefID"`
	InvoiceID      kit.Text `json:"InvoiceID"`
	Amount         kit.Text `json:"Amount"`
	MaskCardNumber string   `json:"MaskCardNumber"`
}

// Purchase registers the payment, in tomans, and sends the payer to the
// payment page.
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
	var a answer
	_, err = g.call(ctx, "/webservice/rest/PaymentRequest", purchaseRequest{
		MerchantID:  g.cfg.MerchantID,
		Amount:      tomans,
		InvoiceID:   tx.OrderID,
		Description: kit.Description(inv, g.cfg.Description),
		FullName:    inv.Payer.Name,
		Email:       inv.Payer.Email,
		Mobile:      kit.Mobile(inv.Payer.Mobile),
		CallbackURL: callback,
	}, &a)
	switch {
	case err != nil:
		return nil, err
	case a.Status != "100":
		return nil, refusal(a)
	case a.Authority == "":
		return nil, errors.New("the answer of the gateway has no authority")
	}
	tx.ID = a.Authority
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: baseURL + "/startPay/" + url.PathEscape(tx.ID)},
	}, nil
}

type verifyRequest struct {
	MerchantID string `json:"MerchantID"`
	Authority  string `json:"Authority"`
	Amount     int64  `json:"Amount"`
}

// Verify confirms the payment. The callback has the parameters
// PaymentStatus, Authority and InvoiceID.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if params.Get("PaymentStatus") != "OK" {
		return nil, &kit.Refusal{Message: "تراکنش از سوی کاربر لغو شد", Err: gopay.ErrNotPaid}
	}
	if tx.ID == "" || params.Get("Authority") != tx.ID {
		return nil, &kit.Refusal{Message: "اطلاعات تراکنش دریافتی با صورتحساب همخوانی ندارد", Err: gopay.ErrMismatch}
	}
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	var a answer
	fields, err := g.call(ctx, "/webservice/rest/PaymentVerification",
		verifyRequest{MerchantID: g.cfg.MerchantID, Authority: tx.ID, Amount: tomans}, &a)
	switch {
	case err != nil:
		return nil, err
	case a.Status != "100" && a.Status != "101":
		return nil, refusal(a)
	case a.RefID == "":
		return nil, errors.New("the answer of the gateway has no reference id")
	case a.Amount != "" && a.Amount.String() != strconv.FormatInt(tomans, 10),
		a.InvoiceID != "" && a.InvoiceID.String() != tx.OrderID:
		return nil, &kit.Refusal{Message: "the gateway verified another payment", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = a.RefID.String()
	receipt := &gopay.Receipt{Transaction: tx, Card: a.MaskCardNumber, Details: kit.Details(fields)}
	if a.Status == "101" {
		return receipt, refusal(a)
	}
	return receipt, nil
}

// call posts to the web service and reads its answer into a, and into
// fields for the details of receipts.
func (g *Gateway) call(ctx context.Context, path string, body any, a *answer) (map[string]any, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, baseURL+path, nil, body)
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	if err := resp.Decode(a); err != nil {
		return nil, err
	}
	return fields, nil
}

func refusal(a answer) *kit.Refusal {
	code := a.Status.String()
	message, ok := translations[code]
	switch {
	case ok:
	case a.Message != "":
		message = a.Message
	default:
		message = "خطای ناشناخته رخ داده است. لطفا مجدد تلاش کنید"
	}
	return &kit.Refusal{Code: code, Message: message, Err: meanings[code]}
}

var meanings = map[string]error{
	"-15": gopay.ErrNotPaid,
	"-16": gopay.ErrMismatch,
	"101": gopay.ErrAlreadyVerified,
}

var translations = map[string]string{
	"-1":  "درخواست باید از طریق وب سرویس ارسال شود",
	"-2":  "مقداری برای MerchantID ارسال نشده است",
	"-3":  "مقداری برای Amount ارسال نشده است",
	"-4":  "مقداری برای CallbackURL ارسال نشده است",
	"-5":  "حداقل مبلغ قابل پرداخت 2,000 تومان می‌باشد",
	"-6":  "MerchantID وارد شده در سیستم یافت نشد",
	"-7":  "MerchantID وارد شده فعال نیست",
	"-8":  "سطح اکانت شما بنفش نیست، لذا امکان استفاده از وبسرویس را ندارید",
	"-9":  "IP معتبر نیست",
	"-10": "آدرس بازگشتی با آدرس درگاه پرداخت ثبت شده همخوانی ندارد",
	"-11": "خطا در وب سرویس - ایجاد تراکنش با خطا مواجه شد",
	"-12": "مقدار Authority ارسالی معتبر نیست - تراکنش یافت نشد",
	"-13": "مقداری برای Authority ارسال نشده است",
	"-14": "اطلاعات تراکنش یافت نشد، مقدار Authority را بررسی کنید",
	"-15": "تراکنش پرداخت نشده است",
	"-16": "مبلغ ارسال شده با مبلغ تراکنش یکسان نیست",
	"-17": "دسترسی شما به این تراکنش رد شد (Authority این تراکنش برای MerchantID شما نیست)",
	"-18": "پرداخت موفق بوده، اما بروزرسانی کیف پول پذیرنده با مشکل مواجه شد",
	"-19": "وضعیت تراکنش نامشخص است",
	"-20": "شماره کارت ارسال شده معتبر نیست",
	"-21": "شماره کارت پرداخت‌کننده با کارت مجاز به پرداخت مطابقت ندارد",
	"101": "عملیات پرداخت موفق بوده و قبلا PaymentVerification انجام شده است",
	"102": "اتصال به وب سرویس انجام نشد",
}
