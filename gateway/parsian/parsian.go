// Package parsian is the gateway of Parsian, https://pec.ir, through its
// SOAP services.
package parsian

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/soap"
)

// Name is the name of the gateway.
const Name = "parsian"

const (
	saleURL          = "https://pec.shaparak.ir/NewIPGServices/Sale/SaleService.asmx"
	saleNamespace    = "https://pec.Shaparak.ir/NewIPGServices/Sale/SaleService"
	confirmURL       = "https://pec.shaparak.ir/NewIPGServices/Confirm/ConfirmService.asmx"
	confirmNamespace = "https://pec.Shaparak.ir/NewIPGServices/Confirm/ConfirmService"
	payURL           = "https://pec.shaparak.ir/NewIPG/"
)

// Config configures the gateway.
type Config struct {
	PIN         string // required: the login account of the merchant
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the additional data of invoices without a description; empty means "payment using parsian"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Parsian.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Parsian.
func New(cfg Config) (*Gateway, error) {
	if cfg.PIN == "" {
		return nil, errors.New("parsian: the config has no pin")
	}
	if cfg.Description == "" {
		cfg.Description = "payment using parsian"
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call calls the operation of the service with the request data given.
func (g *Gateway) call(ctx context.Context, endpoint, namespace, operation string, data ...soap.Param) (*soap.Answer, error) {
	return soap.Call(ctx, g.http, endpoint, namespace+"/"+operation, soap.Request{
		Namespace: namespace,
		Operation: operation,
		Qualified: true,
		Params:    []soap.Param{{Name: "requestData", Params: data}},
	})
}

// Purchase registers the payment and sends the payer to the gateway. The
// order id of Parsian is the order id of the transaction as a number.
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
	answer, err := g.call(ctx, saleURL, saleNamespace, "SalePaymentRequest",
		soap.Param{Name: "LoginAccount", Value: g.cfg.PIN},
		soap.Param{Name: "Amount", Value: strconv.FormatInt(rials, 10)},
		soap.Param{Name: "OrderId", Value: strconv.FormatInt(kit.NumericID(tx.OrderID), 10)},
		soap.Param{Name: "CallBackUrl", Value: callback},
		soap.Param{Name: "AdditionalData", Value: kit.Description(inv, g.cfg.Description)},
		soap.Param{Name: "Originator", Value: kit.Mobile(inv.Payer.Mobile)},
	)
	if err != nil {
		return nil, err
	}
	status, token := answer.Get("Status"), answer.Get("Token")
	if status != "0" || token == "" || token == "0" {
		return nil, &kit.Refusal{Code: status, Message: message(status, answer.Get("Message"))}
	}
	tx.ID = token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL, Fields: map[string]string{"Token": tx.ID}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters Token,
// status and OrderId.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "Token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.SameID(params, "OrderId", strconv.FormatInt(kit.NumericID(tx.OrderID), 10)); err != nil {
		return nil, err
	}
	if status := params.Get("status"); status != "" && status != "0" {
		return nil, &kit.Refusal{Code: status, Message: message(status, ""), Err: gopay.ErrNotPaid}
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	answer, err := g.call(ctx, confirmURL, confirmNamespace, "ConfirmPayment",
		soap.Param{Name: "LoginAccount", Value: g.cfg.PIN},
		soap.Param{Name: "Token", Value: tx.ID},
	)
	if err != nil {
		return nil, err
	}
	status, rrn := answer.Get("Status"), answer.Get("RRN")
	paid := rrnOK(rrn)
	var verifiedBefore error
	switch {
	case status == "0" && paid:
	case status == "-1533" && paid:
		verifiedBefore = &kit.Refusal{Code: status, Message: message(status, ""), Err: gopay.ErrAlreadyVerified}
	case status == "0":
		return nil, &kit.Refusal{Code: status, Message: "the gateway confirmed the payment without its RRN"}
	default:
		return nil, &kit.Refusal{Code: cmp.Or(status, "-32768"), Message: message(status, answer.Get("Message"))}
	}
	tx.ReferenceID = rrn
	details := kit.Params(params, "Token", "status", "OrderId", "TerminalNo", "RRN", "HashCardNumber", "Amount")
	details["RRN"] = rrn
	return &gopay.Receipt{Transaction: tx, Card: answer.Get("CardNumberMasked"), Details: details}, verifiedBefore
}

// rrnOK reports whether the RRN is of a payment, which a positive number is.
func rrnOK(rrn string) bool {
	n, err := strconv.ParseInt(rrn, 10, 64)
	return err == nil && n > 0
}

// message returns the message of the status, else the message of the
// gateway.
func message(status, fallback string) string {
	if m, ok := messages[status]; ok {
		return m
	}
	return cmp.Or(fallback, "خطای ناشناخته رخ داده است")
}

var messages = map[string]string{
	"-32768": "خطای ناشناخته رخ داده است",
	"-1552":  "برگشت تراکنش مجاز نمی باشد",
	"-1551":  "برگشت تراکنش قبلاً انجام شده است",
	"-1550":  "برگشت تراکنش در وضعیت جاری امکان پذیر نمی باشد",
	"-1549":  "زمان مجاز برای درخواست برگشت تراکنش به اتمام رسیده است",
	"-1548":  "فراخوانی سرویس درخواست پرداخت قبض ناموفق بود",
	"-1540":  "تایید تراکنش ناموفق می باشد",
	"-1536":  "فراخوانی سرویس درخواست شارژ تاپ آپ ناموفق بود",
	"-1533":  "تراکنش قبلاً تایید شده است",
	"-1532":  "تراکنش از سوی پذیرنده تایید شد",
	"-1531":  "تایید تراکنش ناموفق امکان پذیر نمی باشد",
	"-1530":  "پذیرنده مجاز به تایید این تراکنش نمی باشد",
	"-1528":  "اطلاعات پرداخت یافت نشد",
	"-1527":  "انجام عملیات درخواست پرداخت تراکنش خرید ناموفق بود",
	"-1507":  "تراکنش برگشت به سوئیچ ارسال شد",
	"-1505":  "تایید تراکنش توسط پذیرنده انجام شد",
	"-1000":  "خطا در دریافت اطلاعات از سوئیچ",
	"-138":   "عملیات پرداخت توسط کاربر لغو شد",
	"-132":   "مبلغ تراکنش کمتر از حداقل مجاز میباشد",
	"-131":   "Token نامعتبر می باشد",
	"-130":   "Token زمان منقضی شده است",
	"-128":   "قالب آدرس IP معتبر نمی باشد",
	"-127":   "آدرس اینترنتی معتبر نمی باشد",
	"-126":   "کد شناسایی پذیرنده معتبر نمی باشد",
	"-121":   "رشته داده شده بطور کامل عددی نمی باشد",
	"-120":   "طول داده ورودی معتبر نمی باشد",
	"-119":   "سازمان نامعتبر می باشد",
	"-118":   "مقدار ارسال شده عدد نمی باشد",
	"-117":   "طول رشته کم تر از حد مجاز می باشد",
	"-116":   "طول رشته بیش از حد مجاز می باشد",
	"-115":   "شناسه پرداخت نامعتبر می باشد",
	"-114":   "شناسه قبض نامعتبر می باشد",
	"-113":   "پارامتر ورودی خالی می باشد",
	"-112":   "شماره سفارش تکراری است",
	"-111":   "مبلغ تراکنش بیش از حد مجاز پذیرنده می باشد",
	"-108":   "قابلیت برگشت تراکنش برای پذیرنده غیر فعال می باشد",
	"-107":   "قابلیت ارسال تاییده تراکنش برای پذیرنده غیر فعال می باشد",
	"-106":   "قابلیت شارژ برای پذیرنده غیر فعال می باشد",
	"-105":   "قابلیت تاپ آپ برای پذیرنده غیر فعال می باشد",
	"-104":   "قابلیت پرداخت قبض برای پذیرنده غیر فعال می باشد",
	"-103":   "قابلیت خرید برای پذیرنده غیر فعال می باشد",
	"-102":   "تراکنش با موفقیت برگشت داده شد",
	"-101":   "پذیرنده احراز هویت نشد",
	"-100":   "پذیرنده غیرفعال می باشد",
	"-1":     "خطای سرور",
	"0":      "عملیات موفق می باشد",
	"1":      "صادرکننده کارت از انجام تراکنش صرف نظر کرد",
	"2":      "عملیات تاییدیه این تراکنش قبلا با موفقیت صورت پذیرفته است",
	"3":      "پذیرنده فروشگاهی نامعتبر می باشد",
	"5":      "از انجام تراکنش صرف نظر شد",
	"6":      "بروز خطای ناشناخته",
	"8":      "با تشخیص هویت دارنده کارت، تراکنش موفق می باشد",
	"9":      "درخواست رسیده در حال پی گیری و انجام است",
	"10":     "تراکنش با مبلغی پایین تر از مبلغ درخواستی (کمبود حساب مشتری) پذیرفته شده است",
	"12":     "تراکنش نامعتبر است",
	"13":     "مبلغ تراکنش نادرست است",
	"14":     "شماره کارت ارسالی نامعتبر است (وجود ندارد)",
	"15":     "صادرکننده کارت نامعتبر است (وجود ندارد)",
	"17":     "مشتری درخواست کننده حذف شده است",
	"20":     "در موقعیتی که سوئیچ جهت پذیرش تراکنش نیازمند پرس و جو از کارت است ممکن است درخواست از کارت (ترمینال) بنماید این پیام مبین نامعتبر بودن جواب است",
	"21":     "در صورتی که پاسخ به درخواست ترمینال نیازمند هیچ پاسخ خاص یا عملکردی نباشیم این پیام را خواهیم داشت",
	"22":     "تراکنش مشکوک به بد عمل کردن (کارت، ترمینال، دارنده کارت) بوده است لذا پذیرفته نشده است",
	"30":     "قالب پیام دارای اشکال است",
	"31":     "پذیرنده توسط سوئیچ پشتیبانی نمی شود",
	"32":     "تراکنش به صورت غیر قطعی کامل شده است (به عنوان مثال تراکنش سپرده گذاری که از دید مشتری کامل شده است ولی می بایست تکمیل گردد)",
	"33":     "تاریخ انقضای کارت سپری شده است",
	"38":     "تعداد دفعات ورود رمز غلط بیش از حد مجاز است. کارت توسط دستگاه ضبط شود",
	"39":     "کارت حساب اعتباری ندارد",
	"40":     "عملیات درخواستی پشتیبانی نمی گردد",
	"41":     "کارت مفقودی می باشد",
	"43":     "کارت مسروقه می باشد",
	"45":     "قبض قابل پرداخت نمی باشد",
	"51":     "موجودی کافی نمی باشد",
	"54":     "تاریخ انقضای کارت سپری شده است",
	"55":     "رمز کارت نامعتبر است",
	"56":     "کارت نامعتبر است",
	"57":     "انجام تراکنش مربوطه توسط دارنده کارت مجاز نمی باشد",
	"58":     "انجام تراکنش مربوطه توسط پایانه انجام دهنده مجاز نمی باشد",
	"59":     "کارت مظنون به تقلب است",
	"61":     "مبلغ تراکنش بیش از حد مجاز می باشد",
	"62":     "کارت محدود شده است",
	"63":     "تمهیدات امنیتی نقض گردیده است",
	"65":     "تعداد درخواست تراکنش بیش از حد مجاز می باشد",
	"68":     "پاسخ لازم برای تکمیل یا انجام تراکنش خیلی دیر رسیده است",
	"69":     "تعداد دفعات تکرار رمز از حد مجاز گذشته است",
	"75":     "تعداد دفعات ورود رمز غلط بیش از حد مجاز است",
	"78":     "کارت فعال نیست",
	"79":     "حساب متصل به کارت نامعتبر است یا دارای اشکال است",
	"80":     "درخواست تراکنش رد شده است",
	"81":     "کارت پذیرفته نشد",
	"83":     "سرویس دهنده سوئیچ کارت تراکنش را نپذیرفته است",
	"84":     "در تراکنش هایی که انجام آن مستلزم ارتباط با صادر کننده است در صورت فعال نبودن صادر کننده این پیام در پاسخ ارسال خواهد شد",
	"90":     "سامانه مقصد تراکنش در حال انجام عملیات پایان روز می باشد",
	"91":     "سیستم صدور مجوز انجام تراکنش موقتا غیر فعال است و یا زمان تعیین شده برای صدور مجوز به پایان رسیده است",
	"92":     "مقصد تراکنش پیدا نشد",
	"93":     "امکان تکمیل تراکنش وجود ندارد",
	"94":     "ارسال تکراری تراکنش بوجود آمده است",
	"95":     "در عملیات مغایرت گیری ترمینال اشکال رخ داده است",
	"96":     "اشکال در عملکرد سیستم",
	"97":     "تراکنش از سوی صادرکننده کارت مردود شده است",
	"99":     "خطای صادرکننده",
	"200":    "سایر خطاهای سامانه های بانکی",
}
