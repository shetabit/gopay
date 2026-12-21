// Package rayanpay is the gateway of Rayanpay, https://rayanpay.com.
package rayanpay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
	"github.com/shetabit/gopay/internal/oauth"
)

// Name is the name of the gateway.
const Name = "rayanpay"

const (
	tokenURL = "https://pms.rayanpay.com/api/v1/auth/token/generate"
	startURL = "https://pms.rayanpay.com/api/v1/ipg/payment/start"
	parseURL = "https://pms.rayanpay.com/api/v1/ipg/payment/response/parse"
	// mellatURL is where the payer goes when the page of the bank does not
	// tell.
	mellatURL = "https://bpm.shaparak.ir/pgwchannel/startpay.mellat"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	ClientID    string
	Username    string
	Password    string
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Rayanpay.
type Gateway struct {
	cfg   Config
	http  httpx.Client
	token oauth.Token
}

// New returns the gateway of Rayanpay.
func New(cfg Config) (*Gateway, error) {
	if cfg.ClientID == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("rayanpay: the config needs a client id, a username and a password")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

var mobilePattern = regexp.MustCompile(`^989\d{9}$`)

// Purchase registers the payment and sends the payer to the bank that
// Rayanpay chose. The id of the transaction is a new reference id, which
// the callback URL carries along with the price and the mobile. The payer
// needs a mobile, and the amount must be over 10000 rials.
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
	if rials <= 10000 {
		return nil, fmt.Errorf("%w: Rayanpay takes more than 10000 rials", gopay.ErrInvalidAmount)
	}
	if inv.Payer.Mobile == "" {
		return nil, fmt.Errorf("%w: Rayanpay needs the mobile of the payer", gopay.ErrMissingData)
	}
	mobile := kit.InternationalMobile(inv.Payer.Mobile)
	if !mobilePattern.MatchString(mobile) {
		mobile = ""
	}
	callback, err := kit.CallbackURL(inv, g.cfg.CallbackURL)
	if err != nil {
		return nil, err
	}
	back, err := url.Parse(callback)
	if err != nil {
		return nil, fmt.Errorf("the callback URL: %w", err)
	}
	tx := gopay.Transaction{Gateway: Name, ID: kit.RandomNumber(15), OrderID: kit.OrderID(inv), Amount: inv.Amount}
	query := back.Query()
	query.Set("referenceId", tx.ID)
	query.Set("price", strconv.FormatInt(rials, 10))
	query.Set("mobile", mobile)
	back.RawQuery = query.Encode()
	var a struct {
		BankRedirectHTML string `json:"bankRedirectHtml"`
	}
	if err := g.call(ctx, startURL, startMessages, map[string]any{
		"referenceId":          json.Number(tx.ID),
		"amount":               rials,
		"msisdn":               mobile,
		"gatewayId":            100,
		"callbackUrl":          back.String(),
		"gateSwitchingAllowed": true,
	}, &a); err != nil {
		return nil, err
	}
	redirect, err := bankForm(a.BankRedirectHTML)
	if err != nil {
		return nil, err
	}
	return &gopay.Checkout{Transaction: tx, Redirect: redirect}, nil
}

var (
	formTag   = regexp.MustCompile(`(?is)<form\b[^>]*>`)
	inputTag  = regexp.MustCompile(`(?is)<input\b[^>]*>`)
	attribute = regexp.MustCompile(`(?is)\b([a-z_:-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>/]+))`)
)

func attributes(tag string) map[string]string {
	attrs := map[string]string{}
	for _, m := range attribute.FindAllStringSubmatch(tag, -1) {
		attrs[strings.ToLower(m[1])] = html.UnescapeString(m[2] + m[3] + m[4])
	}
	return attrs
}

// bankForm returns the redirect of the form on the page of the bank, which
// must have a RefId. A page without a form goes to Mellat.
func bankForm(page string) (gopay.Redirect, error) {
	redirect := gopay.Redirect{Method: http.MethodPost, URL: mellatURL, Fields: map[string]string{"x_GateChanged": "0"}}
	if tag := formTag.FindString(page); tag != "" {
		form := attributes(tag)
		if form["action"] != "" {
			redirect.URL, redirect.Fields = form["action"], map[string]string{}
		}
		if strings.EqualFold(form["method"], http.MethodGet) {
			redirect.Method = http.MethodGet
		}
	}
	for _, tag := range inputTag.FindAllString(page, -1) {
		if input := attributes(tag); input["name"] != "" {
			redirect.Fields[input["name"]] = input["value"]
		}
	}
	if redirect.Fields["RefId"] == "" {
		return gopay.Redirect{}, errors.New("پاسخ درگاه فاقد شناسه پرداخت (RefId) است")
	}
	return redirect, nil
}

// Verify has Rayanpay parse the answer of the bank, which the callback has
// along with the referenceId, the price and the mobile that Purchase put
// in the callback URL.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "referenceId", tx.ID); err != nil {
		return nil, err
	}
	if _, err := strconv.ParseInt(tx.ID, 10, 64); err != nil {
		return nil, fmt.Errorf("%w: the id of the transaction is not a reference id of Rayanpay", gopay.ErrMissingData)
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	content := url.Values{}
	for name, values := range params {
		if name != "referenceId" && name != "price" && name != "mobile" {
			content[name] = values
		}
	}
	var fields map[string]any
	if err := g.call(ctx, parseURL, parseMessages, map[string]any{"referenceId": json.Number(tx.ID), "content": content.Encode()}, &fields); err != nil {
		var refusal *kit.Refusal
		if errors.As(err, &refusal) {
			switch refusal.Code {
			case "601":
				refusal.Err = gopay.ErrNotPaid
			case "600":
				refusal.Err = gopay.ErrPending
			}
		}
		return nil, err
	}
	details := kit.Details(fields)
	if amount, err := strconv.ParseInt(details["amount"], 10, 64); err == nil && amount != rials {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = details["paymentId"]
	return &gopay.Receipt{Transaction: tx, Details: details}, nil
}

// fetch gets a token, which serves one call. Rayanpay answers with the
// token itself, or with JSON that has it.
func (g *Gateway) fetch(ctx context.Context) (string, time.Duration, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, tokenURL, nil, map[string]string{
		"clientId": g.cfg.ClientID, "userName": g.cfg.Username, "password": g.cfg.Password,
	})
	if err != nil {
		return "", 0, err
	}
	if resp.Status != http.StatusOK {
		code := strconv.Itoa(resp.Status)
		return "", 0, &kit.Refusal{Code: code, Message: message(tokenMessages, code)}
	}
	token := strings.TrimSpace(string(resp.Body))
	var object struct {
		AccessToken string `json:"accessToken"`
		Token       string `json:"token"`
	}
	var text string
	switch {
	case json.Unmarshal(resp.Body, &object) == nil:
		token = object.AccessToken + object.Token
	case json.Unmarshal(resp.Body, &text) == nil:
		token = text
	}
	if token == "" {
		return "", 0, errors.New("the gateway gave no token")
	}
	return token, 0, nil
}

// call posts to the API with a token, and decodes its answer into v. It
// fails with the refusal of the gateway unless the answer is 200 OK.
func (g *Gateway) call(ctx context.Context, url string, messages map[string]string, body, v any) error {
	resp, err := g.token.Call(ctx, g.fetch, func(token string) (*httpx.Response, error) {
		return g.http.JSON(ctx, http.MethodPost, url, http.Header{"Authorization": {"Bearer " + token}}, body)
	})
	if err != nil {
		return err
	}
	if resp.Status != http.StatusOK {
		code := strconv.Itoa(resp.Status)
		return &kit.Refusal{Code: code, Message: message(messages, code)}
	}
	return resp.Decode(v)
}

func message(messages map[string]string, code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

var (
	tokenMessages = map[string]string{
		"400": "نقص در پارامترهای ارسالی",
		"401": "کد کاربری/رمز عبور /کلاینت/آی پی نامعتبر است",
		"500": "خطایی سمت سرور رخ داده است",
	}
	startMessages = map[string]string{
		"400": "شناسه ارسالی تکراری می باشد",
		"401": "توکن نامعتبر",
		"601": "اتصال به درگاه خطا دارد (پرداخت ناموفق)",
		"500": "خطایی سمت سرور رخ داده است (احتمال تکراری بودن شماره ref شما یا اگر شماره موبایل دارید باید فرمت زیر باشد 989121112233 )",
	}
	parseMessages = map[string]string{
		"401": "توکن نامعتبر است",
		"500": "خطایی سمت سرور رخ داده است",
		"600": "وضعیت نامشخص",
		"601": "پرداخت ناموفق",
		"602": "پرداخت یافت نشد",
		"608": "قوانین پرداخت یافت نشد (برای پرداخت هایی که قوانین دارند)",
		"609": "وضعیت پرداخت نامعتبر میباشد",
	}
)
