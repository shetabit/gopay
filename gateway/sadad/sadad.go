// Package sadad is the gateway of Sadad, the payment service of Bank Melli,
// https://sadadpsp.ir.
package sadad

import (
	"bytes"
	"cmp"
	"context"
	"crypto/cipher"
	"crypto/des"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "sadad"

const (
	requestURL  = "https://sadad.shaparak.ir/api/v0/Request/PaymentRequest"
	identityURL = "https://sadad.shaparak.ir/api/v0/PaymentByIdentity/PaymentRequest"
	multiURL    = "https://sadad.shaparak.ir/VPG/api/v0/PaymentByMultiIdentityRequest"
	verifyURL   = "https://sadad.shaparak.ir/VPG/api/v0/Advice/Verify"
	payURL      = "https://sadad.shaparak.ir/Purchase"
)

const unknownError = "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد"

// Config configures the gateway.
type Config struct {
	MerchantID  string // required
	TerminalID  string // required
	Key         string // required: the base64 key of the terminal, which signs the requests
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	Description string // the description of invoices without one; empty means "payment using sadad"
	HTTPClient  *http.Client
}

// Gateway is the gateway of Sadad.
type Gateway struct {
	cfg   Config
	block cipher.Block // the triple DES key, which signs the requests
	http  httpx.Client
	now   func() time.Time
}

// New returns the gateway of Sadad.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.TerminalID == "" {
		return nil, errors.New("sadad: the config needs a merchant id and a terminal id")
	}
	key, err := base64.StdEncoding.DecodeString(cfg.Key)
	if err != nil {
		return nil, fmt.Errorf("sadad: the key is not base64: %w", err)
	}
	block, err := des.NewTripleDESCipher(key)
	if err != nil {
		return nil, fmt.Errorf("sadad: the key is no triple DES key: %w", err)
	}
	if cfg.Description == "" {
		cfg.Description = "payment using sadad"
	}
	return &Gateway{cfg: cfg, block: block, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// sign encrypts text with the key in triple DES, in ECB mode with PKCS#7
// padding, and returns it in base64.
func (g *Gateway) sign(text string) string {
	size := g.block.BlockSize()
	padding := size - len(text)%size
	data := append([]byte(text), bytes.Repeat([]byte{byte(padding)}, padding)...)
	for i := 0; i < len(data); i += size {
		g.block.Encrypt(data[i:i+size], data[i:i+size])
	}
	return base64.StdEncoding.EncodeToString(data)
}

// PaymentIdentity is the option of the payment identity of the payment,
// which Sadad settles by.
type PaymentIdentity string

// Gateway returns the name of the gateway that takes the option.
func (PaymentIdentity) Gateway() string { return Name }

// Row is a share of a payment of many identities.
type Row struct {
	IBAN            string
	Amount          gopay.Money
	PaymentIdentity string
}

// MultiIdentity is the option that splits a payment between IBANs, each
// with its payment identity.
type MultiIdentity []Row

// Gateway returns the name of the gateway that takes the option.
func (MultiIdentity) Gateway() string { return Name }

type row struct {
	IBANNumber      string `json:"IbanNumber"`
	Amount          int64  `json:"Amount"`
	PaymentIdentity string `json:"PaymentIdentity"`
}

type multiIdentityData struct {
	MultiIdentityRows []row `json:"MultiIdentityRows"`
}

type requestBody struct {
	MerchantID        string             `json:"MerchantId"`
	ReturnURL         string             `json:"ReturnUrl"`
	LocalDateTime     string             `json:"LocalDateTime"`
	SignData          string             `json:"SignData"`
	TerminalID        string             `json:"TerminalId"`
	Amount            int64              `json:"Amount"`
	OrderID           int64              `json:"OrderId"`
	AdditionalData    string             `json:"additionalData"`
	UserID            string             `json:"UserId"`
	PaymentIdentity   string             `json:"PaymentIdentity,omitempty"`
	MultiIdentityData *multiIdentityData `json:"MultiIdentityData,omitempty"`
}

type answer struct {
	ResCode       kit.Text `json:"ResCode"`
	Token         string   `json:"Token"`
	Description   string   `json:"Description"`
	Amount        kit.Text `json:"Amount"`
	SystemTraceNo kit.Text `json:"SystemTraceNo"`
	OrderID       kit.Text `json:"OrderId"`
}

// Purchase registers the payment and sends the payer to the gateway. It
// takes one of the options PaymentIdentity and MultiIdentity.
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
	tx := gopay.Transaction{Gateway: Name, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	orderID := kit.NumericID(tx.OrderID)
	body := requestBody{
		MerchantID:     g.cfg.MerchantID,
		ReturnURL:      callback,
		LocalDateTime:  g.now().In(kit.Tehran).Format("01/02/2006 3:04:05 pm"),
		SignData:       g.sign(fmt.Sprintf("%s;%d;%d", g.cfg.TerminalID, orderID, rials)),
		TerminalID:     g.cfg.TerminalID,
		Amount:         rials,
		OrderID:        orderID,
		AdditionalData: kit.Description(inv, g.cfg.Description),
		UserID:         kit.Mobile(inv.Payer.Mobile),
	}
	endpoint, err := options(inv, &body)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
	if err != nil {
		return nil, err
	}
	var a answer
	switch err := resp.Decode(&a); {
	case err != nil:
		return nil, err
	case a.ResCode != "0":
		return nil, &kit.Refusal{Code: a.ResCode.String(), Message: cmp.Or(a.Description, translate(a.ResCode.String()))}
	case a.Token == "":
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodGet, URL: payURL, Fields: map[string]string{"Token": tx.ID}},
	}, nil
}

// options sets the options of the invoice in the body, and returns the
// endpoint of the request.
func options(inv gopay.Invoice, body *requestBody) (string, error) {
	endpoint := requestURL
	for _, o := range inv.Options {
		if endpoint != requestURL {
			return "", fmt.Errorf("%w: more than one", gopay.ErrUnsupportedOption)
		}
		switch o := o.(type) {
		case PaymentIdentity:
			body.PaymentIdentity = string(o)
			endpoint = identityURL
		case MultiIdentity:
			data := &multiIdentityData{}
			for _, r := range o {
				amount, err := kit.Rials(r.Amount)
				if err != nil {
					return "", err
				}
				data.MultiIdentityRows = append(data.MultiIdentityRows, row{IBANNumber: r.IBAN, Amount: amount, PaymentIdentity: r.PaymentIdentity})
			}
			body.MultiIdentityData = data
			endpoint = multiURL
		default:
			return "", kit.UnsupportedOption(o)
		}
	}
	return endpoint, nil
}

// Verify confirms the payment. The callback has the parameters ResCode,
// token and OrderId.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if code := params.Get("ResCode"); code != "0" {
		return nil, &kit.Refusal{Code: code, Message: translate(code), Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	resp, err := g.http.JSON(ctx, http.MethodPost, verifyURL, nil, map[string]string{"Token": tx.ID, "SignData": g.sign(tx.ID)})
	if err != nil {
		return nil, err
	}
	var (
		a      answer
		fields map[string]any
	)
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	switch {
	case a.ResCode != "0":
		return nil, &kit.Refusal{Code: a.ResCode.String(), Message: translate(a.ResCode.String())}
	case a.SystemTraceNo == "":
		return nil, errors.New("the answer of the gateway has no trace number")
	case a.Amount != "" && a.Amount.String() != strconv.FormatInt(rials, 10),
		a.OrderID != "" && a.OrderID.String() != strconv.FormatInt(kit.NumericID(tx.OrderID), 10):
		return nil, &kit.Refusal{Message: "the gateway verified another payment", Err: gopay.ErrMismatch}
	}
	if err := resp.Decode(&fields); err != nil {
		return nil, err
	}
	tx.ReferenceID = a.SystemTraceNo.String()
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

func translate(code string) string {
	if message, ok := translations[code]; ok {
		return message
	}
	return unknownError
}

var translations = map[string]string{
	"0":    "تراکنش با موفقیت انجام شد",
	"3":    "پذيرنده کارت فعال نیست لطفا با بخش امور پذيرندگان، تماس حاصل فرمائید",
	"23":   "پذيرنده کارت نا معتبر لطفا با بخش امور پذيرندگان، تماس حاصل فرمائید",
	"58":   "انجام تراکنش مربوطه توسط پايانه ی انجام دهنده مجاز نمی باشد",
	"61":   "مبلغ تراکنش از حد مجاز بالاتر است",
	"101":  "مهلت ارسال تراکنش به پايان رسیده است",
	"1000": "ترتیب پارامترهای ارسالی اشتباه می باشد",
	"1001": "پارامترهای پرداخت اشتباه می باشد",
	"1002": "خطا در سیستم- تراکنش ناموفق",
	"1003": "IP پذيرنده اشتباه است",
	"1004": "شماره پذيرنده اشتباه است",
	"1005": "خطای دسترسی:لطفا بعدا تلاش فرمايید",
	"1006": "خطا در سیستم",
	"1011": "درخواست تکراری- شماره سفارش تکراری می باشد",
	"1012": "اطلاعات پذيرنده صحیح نیست، يکی از موارد تاريخ،زمان يا کلید تراکنش اشتباه است",
	"1015": "پاسخ خطای نامشخص از سمت مرکز",
	"1017": "مبلغ درخواستی شما جهت پرداخت از حد مجاز تعريف شده برای اين پذيرنده بیشتر است",
	"1018": "اشکال در تاريخ و زمان سیستم. لطفا تاريخ و زمان سرور خود را با بانک هماهنگ نمايید",
	"1019": "امکان پرداخت از طريق سیستم شتاب برای اين پذيرنده امکان پذير نیست",
	"1020": "پذيرنده غیرفعال شده است",
	"1023": "آدرس بازگشت پذيرنده نامعتبر است",
	"1024": "مهر زمانی پذيرنده نامعتبر است",
	"1025": "امضا تراکنش نامعتبر است",
	"1026": "شماره سفارش تراکنش نامعتبر است",
	"1027": "شماره پذيرنده نامعتبر است",
	"1028": "شماره ترمینال پذيرنده نامعتبر است",
	"1029": "آدرس IP پرداخت در محدوده آدرس های معتبر اعلام شده توسط پذيرنده نیست",
	"1030": "آدرس Domain پرداخت در محدوده آدرس های معتبر اعلام شده توسط پذیرنده نیست",
	"1031": "مهلت زمانی شما جهت پرداخت به پايان رسیده است.لطفا مجددا سعی بفرمایید",
	"1032": "پرداخت با اين کارت , برای پذيرنده مورد نظر شما امکان پذير نیست",
	"1033": "به علت مشکل در سايت پذيرنده, پرداخت برای اين پذيرنده غیرفعال شده است",
	"1036": "اطلاعات اضافی ارسال نشده يا دارای اشکال است",
	"1037": "شماره پذيرنده يا شماره ترمینال پذيرنده صحیح نمیباشد",
	"1053": "خطا: درخواست معتبر، از سمت پذيرنده صورت نگرفته است لطفا اطلاعات پذيرنده خود را چک کنید",
	"1055": "مقدار غیرمجاز در ورود اطلاعات",
	"1056": "سیستم موقتا قطع میباشد.لطفا بعدا تلاش فرمايید",
	"1058": "سرويس پرداخت اينترنتی خارج از سرويس می باشد.لطفا بعدا سعی بفرمایید",
	"1061": "اشکال در تولید کد يکتا. لطفا مرورگر خود را بسته و با اجرای مجدد عملیات پرداخت را انجام دهید",
	"1064": "لطفا مجددا سعی بفرمايید",
	"1065": "ارتباط ناموفق .لطفا چند لحظه ديگر مجددا سعی کنید",
	"1066": "سیستم سرويس دهی پرداخت موقتا غیر فعال شده است",
	"1068": "با عرض پوزش به علت بروزرسانی , سیستم موقتا قطع میباشد",
	"1072": "خطا در پردازش پارامترهای اختیاری پذيرنده",
	"1101": "مبلغ تراکنش نامعتبر است",
	"1103": "توکن ارسالی نامعتبر است",
	"1104": "اطلاعات تسهیم صحیح نیست",
	"1105": "تراکنش بازگشت داده شده است(مهلت زمانی به پايان رسیده است)",
}
