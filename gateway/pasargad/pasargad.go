// Package pasargad is the gateway of Pasargad, https://pep.co.ir, through
// its REST API.
package pasargad

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "pasargad"

// Config configures the gateway. All of its credentials are required.
type Config struct {
	BaseURL        string // empty means https://pep.shaparak.ir/dorsa1
	Username       string
	Password       string
	TerminalNumber string
	CallbackURL    string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient     *http.Client
}

// Gateway is the gateway of Pasargad.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
	now   func() time.Time
}

// New returns the gateway of Pasargad.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" || cfg.TerminalNumber == "" {
		return nil, errors.New("pasargad: the config needs a username, a password and a terminal number")
	}
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, "https://pep.shaparak.ir/dorsa1"), "/")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type purchaseRequest struct {
	Invoice        string `json:"invoice"`
	InvoiceDate    string `json:"invoiceDate"`
	Amount         int64  `json:"amount"`
	ServiceCode    int    `json:"serviceCode"`
	TerminalNumber string `json:"terminalNumber"`
	CallbackAPI    string `json:"callbackApi"`
}

// Purchase registers the payment and sends the payer to the gateway. The id
// of the transaction is its invoice number: the order id of the
// transaction as a number.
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
	tx.ID = strconv.FormatInt(kit.NumericID(tx.OrderID), 10)
	var data struct {
		URL string `json:"url"`
	}
	if _, err := g.call(ctx, "/api/payment/purchase", purchaseRequest{
		Invoice:        tx.ID,
		InvoiceDate:    g.now().In(kit.Tehran).Format("2006/01/02 15:04:05"),
		Amount:         rials,
		ServiceCode:    8,
		TerminalNumber: g.cfg.TerminalNumber,
		CallbackAPI:    callback,
	}, &data); err != nil {
		return nil, err
	}
	if data.URL == "" {
		return nil, errors.New("the answer of the gateway has no url")
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodGet, URL: data.URL}}, nil
}

// Verify confirms the payment. The callback has the parameter invoiceId.
// A payment confirmed before fails with gopay.ErrAlreadyVerified along with
// its receipt.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if tx.ID == "" || params.Get("invoiceId") != tx.ID {
		return nil, &kit.Refusal{Message: "شماره فاکتور بازگشتی از درگاه با شماره فاکتور پرداخت مطابقت ندارد.", Err: gopay.ErrMismatch}
	}
	var in struct {
		Status        kit.Text `json:"status"`
		Amount        kit.Text `json:"amount"`
		URL           string   `json:"url"`
		TransactionID kit.Text `json:"transactionId"`
	}
	fields, err := g.call(ctx, "/api/payment/payment-inquiry", map[string]string{"invoiceId": tx.ID}, &in)
	if err != nil {
		return nil, err
	}
	var verifiedBefore error
	switch code := in.Status.String(); code {
	case "0":
	case "13029":
		verifiedBefore = &kit.Refusal{Code: code, Message: message(code, ""), Err: gopay.ErrAlreadyVerified}
	case "13021", "13022", "13025":
		return nil, &kit.Refusal{Code: code, Message: message(code, ""), Err: gopay.ErrNotPaid}
	default:
		return nil, &kit.Refusal{Code: code, Message: message(code, "")}
	}
	if rials, _ := kit.Rials(tx.Amount); in.Amount.String() != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = in.TransactionID.String()
	receipt := &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}
	if verifiedBefore != nil {
		return receipt, verifiedBefore
	}
	var confirmed struct {
		MaskedCardNumber string `json:"maskedCardNumber"`
	}
	if _, err := g.call(ctx, "/api/payment/confirm-transactions", map[string]string{"invoice": tx.ID, "urlId": in.URL}, &confirmed); err != nil {
		return nil, err
	}
	receipt.Card = confirmed.MaskedCardNumber
	return receipt, nil
}

type answer struct {
	ResultCode kit.Text        `json:"resultCode"`
	ResultMsg  string          `json:"resultMsg"`
	Token      string          `json:"token"`
	Data       json.RawMessage `json:"data"`
}

// refusal returns the refusal of the answer, unless its result code is 0.
func (a *answer) refusal() *kit.Refusal {
	if a.ResultCode == "0" {
		return nil
	}
	return &kit.Refusal{Code: a.ResultCode.String(), Message: message(a.ResultCode.String(), a.ResultMsg)}
}

// fetch gets a token, which serves one call, as Pasargad does not tell how
// long it lasts.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+"/token/getToken", nil, map[string]string{
		"username": g.cfg.Username, "password": g.cfg.Password,
	})
	if err != nil {
		return "", 0, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return "", 0, err
	}
	if r := a.refusal(); r != nil {
		return "", 0, r
	}
	if a.Token == "" {
		return "", 0, &kit.Refusal{Message: cmp.Or(a.ResultMsg, "Invalid Authentication")}
	}
	return a.Token, 0, nil
}

// call posts to the API with a token, and returns the data of its answer
// as v and as fields. It fails with the refusal of the gateway unless the
// result code is 0.
func (g *Gateway) call(ctx context.Context, path string, body, v any) (map[string]any, error) {
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		return g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+path, http.Header{"Authorization": {"Bearer " + token}}, body)
	})
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if r := a.refusal(); r != nil {
		return nil, r
	}
	var fields map[string]any
	if err := kit.Decode(a.Data, &fields); err != nil || len(fields) == 0 {
		return nil, &kit.Refusal{Message: cmp.Or(a.ResultMsg, "مشکلی در دریافت اطلاعات از بانک به وجود آمده‌است.")}
	}
	if err := json.Unmarshal(a.Data, v); err != nil {
		return nil, resp.Unexpected(err)
	}
	return fields, nil
}

// message returns the message of the code, else the message of the
// gateway.
func message(code, fallback string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return cmp.Or(fallback, "مشکلی در دریافت اطلاعات از بانک به وجود آمده‌است.")
}

var messages = map[string]string{
	"0":     "تراکنش موفق است",
	"1":     "ناموفق",
	"2":     "نامشخص",
	"401":   "مجاز به استفاده از سرویس نیستید",
	"500":   "خطا داخلی سرور",
	"13000": "ورودی نامعتبر است",
	"13001": "آدرس نامعتبر است",
	"13002": "توکن نامعتبر است",
	"13003": "کد رهگیری یکتا نیست",
	"13004": "توکن خالی است",
	"13005": "عدم امکان دسترسی موقت به سرور",
	"13007": "کپچا منقضی شده است",
	"13008": "کپچا اشتباه است",
	"13009": "توکن یافت نشد",
	"13010": "شماره موبایل نامعتبر است",
	"13011": "کد محصول نامعتبر است",
	"13012": "شناسه قبض نامعتبر است",
	"13013": "شناسه پرداخت نامعتبر است",
	"13015": "برای فراخوانی مجدد 2 دقیقه صبر کنید",
	"13016": "تراکنش یافت نشد",
	"13017": "طول ورودی نامعتبر است",
	"13018": "یافت نشد",
	"13019": "کد رهگیری برای کاربر لاگین شده در سیستم وجود ندارد",
	"13020": "خطا هنگام چک کردن کد شرکت",
	"13021": "پرداخت از پیش لغو شده است",
	"13022": "تراکنش پرداخت نشده است",
	"13025": "تراکنش ناموفق است",
	"13026": "شماره کارت نامعتبر است",
	"13027": "شماره موبایل برای شماره کارت وارد شده نیست",
	"13028": "آدرس کالبک نامعتبر است",
	"13029": "تراکنش موفق و تایید شده است",
	"13030": "تراکنش تایید شده و ناموفق است",
	"13031": "تراکنش منتظر تایید است",
	"13032": "کارت منقضی شده است",
	"13033": "تراکنش و بازگشت تراکنش با موفقیت انجام شده است",
	"13035": "تراکنش مجاز به انجام عملیات بازگشت نمی‌باشد",
	"13045": "دارنده کارت تراکنش را لغو کرد",
	"13046": "تراکنش تسویه شده است",
	"13047": "پذیرنده کارت نامعتبر است",
	"13049": "تراکنش کامل نشده است",
	"13054": "تراکنش نامعتبر است",
	"13055": "مبلغ تراکنش نامعتبر است",
	"13056": "صادرکننده کارت نامعتبر است",
	"13057": "تاریخ کارت منقضی شده است",
	"13058": "کارت موقتاً مسدود شده است",
	"13059": "حساب تعریف نشده است",
	"13060": "نوع تراکنش نامعتبر است",
	"13061": "شناسه انتقال نامعتبر است",
	"13062": "تراکنش تکراری",
	"13063": "مبلغ کافی نیست",
	"13064": "پین اشتباه است",
	"13065": "کارت نامعتبر است",
	"13066": "سرویس روی کارت مجاز نیست",
	"13067": "کارت برای ترمینال مجاز نیست",
	"13068": "مبلغ تراکنش بیش از حد مجاز است",
	"13069": "کارت محدود است",
	"13070": "خطای امنیتی",
	"13071": "مبلغ تراکنش با قیمت نهایی مطابقت ندارد",
	"13072": "درخواست تراکنش بیش از حد مجاز است",
	"13073": "حساب غیرفعال است",
	"13074": "کارت توسط ترمینال مسدود شد",
	"13075": "زمان تأییدیه منقضی شده است",
	"13076": "زمان اصلاحیه منقضی شده است",
	"13077": "تراکنش اصلی نامعتبر است",
	"13078": "مبلغ اشتباه است",
	"13079": "روز کاری نامعتبر است",
	"13080": "کارت غیر فعال است",
	"13081": "حساب کارت نامعتبر است",
	"13082": "تراکنش ناموفق است",
	"13083": "داده‌های رمزگذاری شده نامعتبر است",
	"13084": "سوئیچ یا شاپرک خاموش است",
	"13085": "میزبان بانک مقصد پایین است",
	"13086": "اطلاعات تاییدیه نامعتبر است",
	"13087": "سوئیچ یا شاپرک در حال خاموش شدن است",
	"13088": "کلید رمزگذاری شده نامعتبر است",
	"13089": "انجام تراکنش با واسط غیرتماسی مردود شده است، تراکنش با واسط تماسی انجام گردد",
	"13090": "پایان روز کاری",
	"13091": "سوئیچ غیر فعال است",
	"13092": "صادرکننده کارت نامعتبر است",
	"13093": "تراکنش موفقیت‌آمیز نیست",
	"13094": "تراکنش تکراری است",
	"13095": "پین قدیمی اشتباه است",
	"13096": "خطای داخلی سوئیچ",
	"13097": "در حال انجام فرآیند تغییر کلید",
	"13098": "پین استاتیک فراتر از محدودیت",
	"13099": "پایانه فروش نامعتبر است",
	"13300": "پایانه در سیستم غیرفعال است",
	"13301": "فروشگاه در سیستم تعریف نشده است",
	"13302": "فرمت کد ملی نامعتبر است",
	"13303": "پسورد ترمینال نامعتبر است",
	"13304": "شناسه پرداخت نامعتبر است",
	"13305": "داده‌های تراکنش ناکافی است",
	"13306": "کد شارژ نامعتبر است",
	"13307": "مهلت زمانی برای کارت یا پین به پایان رسیده است",
	"13308": "اطلاعات حساب ناشناس است",
	"13309": "مهم نیست",
	"13310": "خطای دیگر",
	"13311": "تمام شارژها فروخته شده",
	"13312": "شارژ موجود نیست",
	"13313": "اپراتور در دسترس نیست",
	"13314": "شماره موبایل خالی است",
	"13315": "در رزرو فاکتور مشکلی وجود دارد",
	"13316": "اصل تراکنش مالی موفق نمی‌باشد",
	"13317": "کپچا اشتباه است",
	"13318": "کد سازمان ناموجود است",
	"13319": "سیستم با اختلال همراه است",
	"13320": "کارت مشکوک به کلاهبرداری",
	"13321": "اطلاعات تکمیلی پایانه موجود نیست",
	"13322": "درخواست رمز پویا بیش از حد مجاز است",
	"13323": "عدم انطباق کد ملی با شماره کارت",
	"13324": "اصل تراکنش مالی موفق نمی‌باشد",
	"13325": "اصل تراکنش یافت نشد",
	"13326": "کارت مسدود است",
	"13327": "کارت به دلایل ویژه مسدود شده است",
	"13328": "موفق با احراز هویت دارنده کارت",
	"13329": "سیستم مشغول است",
	"13331": "کارمزد نامعتبر است",
	"13332": "PSP توسط شاپرک پشتیبانی نمی‌شود",
	"13333": "کارت مشکوک به کلاهبرداری است",
	"13334": "ورود پین از حد مجاز گذشته است",
	"13335": "کارت گمشده است",
	"13336": "کارت حساب عمومی ندارد",
	"13337": "کارت سرقت شده است",
	"13338": "حساب تعریف نشده",
	"13339": "پاسخ خیلی دیر دریافت شد",
	"13340": "کارت یا حساب مبدا در وضعیت نامناسب می‌باشد",
	"13341": "کارت یا حساب مقصد در وضعیت نامناسب می‌باشد",
	"13342": "ورود پین اشتباه بیش از حد مجاز است",
	"13343": "فروشگاه نامعتبر است",
	"13344": "خطای داخلی ثبت کارت",
	"13345": "شماره کارت تکراری است",
	"13346": "فرمت شماره موبایل نامعتبر است",
	"13347": "فرمت شماره شناسنامه نامعتبر است",
	"13348": "کد ملی یا سازمان تکراری است",
	"13350": "خطای اعتبارسنجی",
	"13351": "قالب شماره فاکتور معتبر نیست",
	"13352": "نام کاربری معتبر نیست",
	"13353": "دسترسی اپراتور لغو شد",
	"13354": "دسترسی سرویس لغو شده است",
	"13355": "اعتبار اپراتور کافی نیست",
	"13356": "در رزرو فاکتور مشکلی وجود دارد",
	"13357": "اعتبار سرویس کافی نیست",
	"13358": "وضعیت تراکنش باید نامشخص باشد",
	"13359": "پروتکل یافت نشد",
	"13360": "تراکنش اصلی باید مالی باشد",
	"13361": "تراکنش تسویه ناموفق است",
	"13364": "نوع وصول آنی نامعتبر می‌باشد",
	"13365": "تراکنش پشتیبانی نمی‌شود",
	"13366": "توکن فعال نشده است",
	"13367": "فرمت ورود نامعتبر",
	"13368": "خطای ورود",
	"13369": "فرمت ورودی نامعتبر",
	"13370": "خطای محدودیت در زمان",
	"13371": "خطای دسترسی",
	"13372": "خطای بازیابی آدرس",
	"13373": "گروه ترمینال یافت نشد",
	"13374": "خطای درخواست",
	"13375": "شماره تلفن نامعتبر",
	"13376": "خطای اعتبارسنجی",
	"13377": "خطا در تراکنش",
	"13378": "خطای پروتکل",
	"13379": "پین بلاک نامعتبر است",
	"13380": "CVV2 نامعتبر است",
	"13381": "فرمت نادرست شماره تماس",
	"13382": "خطا در نوع اصلاحیه",
	"13383": "تراکنش تسویه شده است",
	"13384": "رمز اشتباه است",
	"13385": "رکورد تکراری",
	"13386": "خطا در انتقال",
	"13390": "خطا در تغییر سایز تصویر",
	"13391": "خطا در پارامترهای ورودی",
	"13392": "خطا در درخواست رمزنگاری سخت‌افزاری",
	"13393": "درخواستی یافت نشد",
	"13394": "خطا در فرمت ورودی",
	"13395": "تراکنش برگشت از خرید ناموفق است",
	"13396": "خطا در سریال پایانه فروش",
	"13397": "ورود مجدد تراکنش",
	"13398": "درخواست کپچا بیش از حد مجاز است",
	"13399": "ترمینال یافت نشد",
	"13400": "کلید عمومی یافت نشد",
	"13401": "شارژ مورد نظر موجود نیست",
	"13402": "ارجاع دهنده با اطلاعات ثبت شده تطابق ندارد",
	"13403": "شبا معتبر نیست",
	"13404": "خطا در تغییر نوع متغیر",
	"13405": "خطا (مقدار خالی)",
	"13406": "عملیات به خطا خورد",
	"13407": "خطا در احراز هویت",
	"13408": "کد سازمان یافت نشد",
	"13409": "خطا در Offset",
	"13410": "خطا در سایز صفحه",
	"13411": "خطا درهم‌سازی",
	"13412": "خطا در خواندن مقدار",
	"13413": "خطا در عملیات",
	"13414": "خطا در آپدیت",
	"13415": "خطا در خرید شناسه‌دار",
	"13416": "خطای چندشبایی",
	"13417": "عملیات مورد نظر پیاده‌سازی نشده است",
	"13418": "خطا در تاریخ درخواست",
	"13419": "خطا در زمان ورود",
}
