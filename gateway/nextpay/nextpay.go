// Package nextpay is the gateway of NextPay, https://nextpay.org.
package nextpay

import (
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
const Name = "nextpay"

const (
	tokenURL   = "https://nextpay.org/nx/gateway/token"
	verifyURL  = "https://nextpay.org/nx/gateway/verify"
	paymentURL = "https://nextpay.org/nx/gateway/payment/"
)

// Config configures the gateway.
type Config struct {
	APIKey      string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// CustomFields is the option of fields of your own, which NextPay keeps
// with the payment and gives back on its verification.
type CustomFields map[string]string

// Gateway returns the name of the gateway that takes the option.
func (CustomFields) Gateway() string { return Name }

// Gateway is the gateway of NextPay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of NextPay.
func New(cfg Config) (*Gateway, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("nextpay: the config has no api key")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type answer struct {
	Code          kit.Text `json:"code"`
	TransID       string   `json:"trans_id"`
	Amount        kit.Text `json:"amount"`
	CardHolder    string   `json:"card_holder"`
	ShaparakRefID kit.Text `json:"Shaparak_Ref_Id"`
}

// Purchase registers the payment and sends the payer to the gateway. The
// invoice takes the CustomFields option.
func (g *Gateway) Purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	checkout, err := g.purchase(ctx, inv)
	return checkout, kit.Wrap(Name, gopay.OpPurchase, err)
}

func (g *Gateway) purchase(ctx context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	tomans, err := kit.Tomans(inv.Amount)
	if err != nil {
		return nil, err
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	card, err := kit.Card(inv)
	if err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	form := url.Values{
		"api_key":      {g.cfg.APIKey},
		"order_id":     {tx.OrderID},
		"amount":       {strconv.FormatInt(tomans, 10)},
		"callback_uri": {callback},
	}
	for name, value := range map[string]string{
		"customer_phone": kit.Mobile(inv.Payer.Mobile),
		"payer_name":     inv.Payer.Name,
		"payer_desc":     inv.Description,
		"allowed_card":   card,
	} {
		if value != "" {
			form.Set(name, value)
		}
	}
	for _, o := range inv.Options {
		fields, ok := o.(CustomFields)
		if !ok {
			return nil, kit.UnsupportedOption(o)
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		form.Set("custom_json_fields", string(encoded))
	}
	a, _, err := g.call(ctx, tokenURL, form, "-1")
	if err != nil {
		return nil, err
	}
	if tx.ID = a.TransID; tx.ID == "" {
		return nil, errors.New("the answer of the gateway has no transaction id")
	}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: paymentURL + url.PathEscape(tx.ID)},
	}, nil
}

// Verify confirms the payment. The callback has the parameters trans_id,
// order_id and amount.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "trans_id", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	tomans, err := kit.Tomans(tx.Amount)
	if err != nil {
		return nil, err
	}
	amount := strconv.FormatInt(tomans, 10)
	a, fields, err := g.call(ctx, verifyURL, url.Values{
		"api_key":  {g.cfg.APIKey},
		"order_id": {tx.OrderID},
		"amount":   {amount},
		"trans_id": {tx.ID},
	}, "0")
	var refusal *kit.Refusal
	if errors.As(err, &refusal) {
		switch refusal.Code {
		case "-1", "-2", "-4":
			refusal.Err = gopay.ErrNotPaid
		case "-3":
			refusal.Err = gopay.ErrPending
		}
	}
	if err != nil {
		return nil, err
	}
	if a.Amount != "" && a.Amount.String() != amount {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = a.ShaparakRefID.String()
	return &gopay.Receipt{Transaction: tx, Card: a.CardHolder, Details: kit.Details(fields)}, nil
}

// call posts the form to the gateway, and fails with its refusal unless the
// code of its answer is success.
func (g *Gateway) call(ctx context.Context, endpoint string, form url.Values, success string) (*answer, map[string]any, error) {
	resp, err := g.http.Form(ctx, http.MethodPost, endpoint, nil, form)
	if err != nil {
		return nil, nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, nil, err
	}
	if a.Code != kit.Text(success) {
		return nil, nil, &kit.Refusal{Code: a.Code.String(), Message: message(a.Code.String())}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, nil, err
	}
	return &a, fields, nil
}

func message(code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"
}

var messages = map[string]string{
	"0":   "پرداخت تکمیل و با موفقیت انجام شده است",
	"-1":  "منتظر ارسال تراکنش و ادامه پرداخت",
	"-2":  "پرداخت رد شده توسط کاربر یا بانک",
	"-3":  "پرداخت در حال انتظار جواب بانک",
	"-4":  "پرداخت لغو شده است",
	"-20": "کد api_key ارسال نشده است",
	"-21": "کد trans_id ارسال نشده است",
	"-22": "مبلغ ارسال نشده",
	"-23": "لینک ارسال نشده",
	"-24": "مبلغ صحیح نیست",
	"-25": "تراکنش قبلا انجام و قابل ارسال نیست",
	"-26": "مقدار توکن ارسال نشده است",
	"-27": "شماره سفارش صحیح نیست",
	"-28": "مقدار فیلد سفارشی [custom_json_fields] از نوع json نیست",
	"-29": "کد بازگشت مبلغ صحیح نیست",
	"-30": "مبلغ کمتر از حداقل پرداختی است",
	"-31": "صندوق کاربری موجود نیست",
	"-32": "مسیر بازگشت صحیح نیست",
	"-33": "کلید مجوز دهی صحیح نیست",
	"-34": "کد تراکنش صحیح نیست",
	"-35": "ساختار کلید مجوز دهی صحیح نیست",
	"-36": "شماره سفارش ارسال نشد است",
	"-37": "شماره تراکنش یافت نشد",
	"-38": "توکن ارسالی موجود نیست",
	"-39": "کلید مجوز دهی موجود نیست",
	"-40": "کلید مجوزدهی مسدود شده است",
	"-41": "خطا در دریافت پارامتر، شماره شناسایی صحت اعتبار که از بانک ارسال شده موجود نیست",
	"-42": "سیستم پرداخت دچار مشکل شده است",
	"-43": "درگاه پرداختی برای انجام درخواست یافت نشد",
	"-44": "پاسخ دریاف شده از بانک نامعتبر است",
	"-45": "سیستم پرداخت غیر فعال است",
	"-46": "درخواست نامعتبر",
	"-47": "کلید مجوز دهی یافت نشد [حذف شده]",
	"-48": "نرخ کمیسیون تعیین نشده است",
	"-49": "تراکنش مورد نظر تکراریست",
	"-50": "حساب کاربری برای صندوق مالی یافت نشد",
	"-51": "شناسه کاربری یافت نشد",
	"-52": "حساب کاربری تایید نشده است",
	"-60": "ایمیل صحیح نیست",
	"-61": "کد ملی صحیح نیست",
	"-62": "کد پستی صحیح نیست",
	"-63": "آدرس پستی صحیح نیست و یا بیش از ۱۵۰ کارکتر است",
	"-64": "توضیحات صحیح نیست و یا بیش از ۱۵۰ کارکتر است",
	"-65": "نام و نام خانوادگی صحیح نیست و یا بیش از ۳۵ کاکتر است",
	"-66": "تلفن صحیح نیست",
	"-67": "نام کاربری صحیح نیست یا بیش از ۳۰ کارکتر است",
	"-68": "نام محصول صحیح نیست و یا بیش از ۳۰ کارکتر است",
	"-69": "آدرس ارسالی برای بازگشت موفق صحیح نیست و یا بیش از ۱۰۰ کارکتر است",
	"-70": "آدرس ارسالی برای بازگشت ناموفق صحیح نیست و یا بیش از ۱۰۰ کارکتر است",
	"-71": "موبایل صحیح نیست",
	"-72": "بانک پاسخگو نبوده است لطفا با نکست پی تماس بگیرید",
	"-73": "مسیر بازگشت دارای خطا میباشد یا بسیار طولانیست",
	"-90": "بازگشت مبلغ بدرستی انجام شد",
	"-91": "عملیات ناموفق در بازگشت مبلغ",
	"-92": "در عملیات بازگشت مبلغ خطا رخ داده است",
	"-93": "موجودی صندوق کاربری برای بازگشت مبلغ کافی نیست",
	"-94": "کلید بازگشت مبلغ یافت نشد",
}
