// Package omidpay is the gateway of OmidPay, the payment service of Sayan
// Card, https://omidpayment.ir.
package omidpay

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "omidpay"

const (
	tokenURL  = "https://ref.sayancard.ir/ref-payment/RestServices/mts/generateTokenWithNoSign/"
	verifyURL = "https://ref.sayancard.ir/ref-payment/RestServices/mts/verifyMerchantTrans/"
	payURL    = "https://say.shaparak.ir/_ipgw_/MainTemplate/payment/"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	Username    string
	Password    string
	MerchantID  string
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of OmidPay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of OmidPay.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" || cfg.MerchantID == "" {
		return nil, errors.New("omidpay: the config needs a username, a password and a merchant id")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type wsContext struct {
	UserID   string `json:"UserId"`
	Password string `json:"Password"`
}

type tokenRequest struct {
	WSContext   wsContext `json:"WSContext"`
	TransType   string    `json:"TransType"`
	ReserveNum  string    `json:"ReserveNum"`
	MerchantID  string    `json:"MerchantId"`
	Amount      int64     `json:"Amount"`
	RedirectURL string    `json:"RedirectUrl"`
}

type verifyRequest struct {
	WSContext wsContext `json:"WSContext"`
	Token     string    `json:"Token"`
	RefNum    string    `json:"RefNum"`
}

type answer struct {
	Result string   `json:"Result"`
	Token  string   `json:"Token"`
	RefNum kit.Text `json:"RefNum"`
}

// Purchase registers the payment and sends the payer to the gateway.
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
	a, err := g.call(ctx, tokenURL, tokenRequest{
		WSContext:   g.context(),
		TransType:   "EN_GOODS",
		ReserveNum:  tx.OrderID,
		MerchantID:  g.cfg.MerchantID,
		Amount:      rials,
		RedirectURL: callback,
	})
	if err != nil {
		return nil, err
	}
	if a.Token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"token": tx.ID, "language": "fa"}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters token and
// RefNum, which a paid payment has.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	refNum := params.Get("RefNum")
	if refNum == "" {
		return nil, &kit.Refusal{Message: "the payer did not pay", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	a, err := g.call(ctx, verifyURL, verifyRequest{WSContext: g.context(), Token: tx.ID, RefNum: refNum})
	if err != nil {
		return nil, err
	}
	tx.ReferenceID = a.RefNum.String()
	if tx.ReferenceID == "" {
		tx.ReferenceID = refNum
	}
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{"RefNum": tx.ReferenceID}}, nil
}

func (g *Gateway) context() wsContext {
	return wsContext{UserID: g.cfg.Username, Password: g.cfg.Password}
}

// call posts to the gateway, and fails with its refusal unless the result of
// its answer is a success.
func (g *Gateway) call(ctx context.Context, endpoint string, body any) (*answer, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, endpoint, nil, body)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Result != "erSucceed" {
		message, ok := translations[a.Result]
		if !ok {
			message = "خطای ناشناخته رخ داده است. در صورت کسر مبلغ از حساب حداکثر پس از 72 ساعت به حسابتان برمیگردد."
		}
		return nil, &kit.Refusal{Code: a.Result, Message: message}
	}
	return &a, nil
}

var translations = map[string]string{
	"erSucceed":                                "سرویس با موفقیت اجراء شد.",
	"erAAS_UseridOrPassIsRequired":             "کد کاربری و رمز الزامی هست.",
	"erAAS_InvalidUseridOrPass":                "کد کاربری یا رمز صحیح نمی باشد.",
	"erAAS_InvalidUserType":                    "نوع کاربر صحیح نمی‌باشد.",
	"erAAS_UserExpired":                        "کاربر منقضی شده است.",
	"erAAS_UserNotActive":                      "کاربر غیر فعال هست.",
	"erAAS_UserTemporaryInActive":              "کاربر موقتا غیر فعال شده است.",
	"erAAS_UserSessionGenerateError":           "خطا در تولید شناسه لاگین",
	"erAAS_UserPassMinLengthError":             "حداقل طول رمز رعایت نشده است.",
	"erAAS_UserPassMaxLengthError":             "حداکثر طول رمز رعایت نشده است.",
	"erAAS_InvalidUserCertificate":             "برای کاربر فایل سرتیفکیت تعریف نشده است.",
	"erAAS_InvalidPasswordChars":               "کاراکترهای غیر مجاز در رمز",
	"erAAS_InvalidSession":                     "شناسه لاگین معتبر نمی‌باشد ",
	"erAAS_InvalidChannelId":                   "کانال معتبر نمی‌باشد.",
	"erAAS_InvalidParam":                       "پارامترها معتبر نمی‌باشد.",
	"erAAS_NotAllowedToService":                "کاربر مجوز سرویس را ندارد.",
	"erAAS_SessionIsExpired":                   "شناسه الگین معتبر نمی‌باشد.",
	"erAAS_InvalidData":                        "داده‌ها معتبر نمی‌باشد.",
	"erAAS_InvalidSignature":                   "امضاء دیتا درست نمی‌باشد.",
	"erAAS_InvalidToken":                       "توکن معتبر نمی‌باشد.",
	"erAAS_InvalidSourceIp":                    "آدرس آی پی معتبر نمی‌باشد.",
	"erMts_ParamIsNull":                        "پارمترهای ورودی خالی می‌باشد.",
	"erMts_UnknownError":                       "خطای ناشناخته",
	"erMts_InvalidAmount":                      "مبلغ معتبر نمی‌باشد.",
	"erMts_InvalidBillId":                      "شناسه قبض معتبر نمی‌باشد.",
	"erMts_InvalidPayId":                       "شناسه پرداخت معتبر نمی‌باشد.",
	"erMts_InvalidEmailAddLen":                 "طول ایمیل معتبر نمی‌باشد.",
	"erMts_InvalidGoodsReferenceIdLen":         "طول شناسه خرید معتبر نمی‌باشد.",
	"erMts_InvalidMerchantGoodsReferenceIdLen": "طول شناسه خرید پذیرنده معتبر نمی‌باشد.",
	"erMts_InvalidMobileNo":                    "فرمت شماره موبایل معتبر نمی‌باشد.",
	"erMts_InvalidPorductId":                   "طول یا فرمت کد محصول معتبر نمی‌باشد.",
	"erMts_InvalidRedirectUrl":                 "طول یا فرمت آدرس صفحه رجوع معتبر نمی‌باشد.",
	"erMts_InvalidReferenceNum":                "طول یا فرمت شماره رفرنس معتبر نمی‌باشد.",
	"erMts_InvalidRequestParam":                "پارامترهای درخواست معتبر نمی‌باشد.",
	"erMts_InvalidReserveNum":                  "طول یا فرمت شماره رزرو معتبر نمی‌باشد.",
	"erMts_InvalidSessionId":                   "شناسه الگین معتبر نمی‌باشد.",
	"erMts_InvalidSignature":                   "طول یا فرمت امضاء دیتا معتبر نمی‌باشد.",
	"erMts_InvalidTerminal":                    "کد ترمینال معتبر نمی‌باشد.",
	"erMts_InvalidToken":                       "توکن معتبر نمی‌باشد.",
	"erMts_InvalidTransType":                   "نوع تراکنش معتبر نمی‌باشد.",
	"erMts_InvalidUniqueId":                    "کد یکتا معتبر نمی‌باشد.",
	"erMts_InvalidUseridOrPass":                "رمز یا کد کاربری معتبر نمی باشد.",
	"erMts_RepeatedBillId":                     "پرداخت قبض تکراری می باشد.",
	"erMts_AASError":                           "کد کاربری و رمز الزامی هست.",
	"erMts_SCMError":                           "خطای سرور مدیریت کانال",
}
