// Package irankish is the gateway of Irankish, https://irankish.com,
// through the third version of its API.
//
// Irankish's servers have needed old TLS ciphers: if the handshake fails,
// give the gateway an HTTPClient whose TLS config allows them.
package irankish

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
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
const Name = "irankish"

const (
	tokenURL   = "https://ikc.shaparak.ir/api/v3/tokenization/make"
	confirmURL = "https://ikc.shaparak.ir/api/v3/confirmation/purchase"
	payURL     = "https://ikc.shaparak.ir/iuiv3/IPG/Index/"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	TerminalID  string
	Password    string // the password of the terminal, in hexadecimal
	AcceptorID  string
	PublicKey   string // the RSA public key that Irankish gave, in PEM
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Irankish.
type Gateway struct {
	cfg  Config
	key  *rsa.PublicKey
	http httpx.Client
	now  func() time.Time
}

// New returns the gateway of Irankish.
func New(cfg Config) (*Gateway, error) {
	if cfg.TerminalID == "" || cfg.Password == "" || cfg.AcceptorID == "" || cfg.PublicKey == "" {
		return nil, errors.New("irankish: the config needs a terminal id, a password, an acceptor id and a public key")
	}
	if _, err := hex.DecodeString(cfg.TerminalID + cfg.Password); err != nil {
		return nil, fmt.Errorf("irankish: the terminal id and the password are not hexadecimal: %w", err)
	}
	key, err := parseKey(cfg.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("irankish: %w", err)
	}
	return &Gateway{cfg: cfg, key: key, http: httpx.Client{HTTP: cfg.HTTPClient}, now: time.Now}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

func parseKey(s string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		return nil, errors.New("the public key is not in PEM")
	}
	if block.Type == "RSA PUBLIC KEY" {
		return x509.ParsePKCS1PublicKey(block.Bytes)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("the public key is not an RSA key")
	}
	return rsaKey, nil
}

type envelope struct {
	Data string `json:"data"`
	IV   string `json:"iv"`
}

// seal returns the authentication envelope of the amount: the hash of the
// terminal, its password and the amount, encrypted with a random key,
// along with that key, which only Irankish can read.
func (g *Gateway) seal(rials int64) (envelope, error) {
	plain, err := hex.DecodeString(fmt.Sprintf("%s%s%012d00", g.cfg.TerminalID, g.cfg.Password, rials))
	if err != nil {
		return envelope{}, err
	}
	n := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(n)}, n)...)
	secret, iv := make([]byte, 16), make([]byte, aes.BlockSize)
	rand.Read(secret)
	rand.Read(iv)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return envelope{}, err
	}
	sealed := make([]byte, len(plain))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(sealed, plain)
	sum := sha256.Sum256(sealed)
	//lint:ignore SA1019 Irankish takes PKCS #1 v1.5, not OAEP.
	data, err := rsa.EncryptPKCS1v15(rand.Reader, g.key, append(secret, sum[:]...))
	if err != nil {
		return envelope{}, err
	}
	return envelope{Data: hex.EncodeToString(data), IV: hex.EncodeToString(iv)}, nil
}

type purchaseRequest struct {
	AcceptorID       string `json:"acceptorId"`
	Amount           int64  `json:"amount"`
	BillInfo         any    `json:"billInfo"`  // null: a purchase pays no bill
	PaymentID        any    `json:"paymentId"` // null: a purchase has no payment id
	RequestID        string `json:"requestId"`
	RequestTimestamp int64  `json:"requestTimestamp"`
	RevertURI        string `json:"revertUri"`
	TerminalID       string `json:"terminalId"`
	TransactionType  string `json:"transactionType"`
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
	sealed, err := g.seal(rials)
	if err != nil {
		return nil, err
	}
	a, err := g.call(ctx, tokenURL, struct {
		Request                purchaseRequest `json:"request"`
		AuthenticationEnvelope envelope        `json:"authenticationEnvelope"`
	}{
		Request: purchaseRequest{
			AcceptorID:       g.cfg.AcceptorID,
			Amount:           rials,
			RequestID:        kit.RandomNumber(15),
			RequestTimestamp: g.now().Unix(),
			RevertURI:        callback,
			TerminalID:       g.cfg.TerminalID,
			TransactionType:  "Purchase",
		},
		AuthenticationEnvelope: sealed,
	})
	if err != nil {
		return nil, err
	}
	var result struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(a.Result, &result); err != nil || result.Token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx := gopay.Transaction{Gateway: Name, ID: result.Token, OrderID: kit.OrderID(inv), Amount: inv.Amount}
	return &gopay.Checkout{
		Transaction: tx,
		Redirect:    gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: map[string]string{"tokenIdentity": tx.ID}},
	}, nil
}

// Verify confirms the payment. The callback has the parameters token,
// responseCode, retrievalReferenceNumber and systemTraceAuditNumber; its
// amount, when it has one, must be the amount of the transaction.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if code := params.Get("responseCode"); code != "00" {
		return nil, &kit.Refusal{Code: code, Message: message(code, ""), Err: gopay.ErrNotPaid}
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	if amount, err := strconv.ParseInt(params.Get("amount"), 10, 64); err == nil && amount != rials {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	rrn := params.Get("retrievalReferenceNumber")
	if rrn == "" {
		return nil, fmt.Errorf("%w: the callback has no retrievalReferenceNumber", gopay.ErrMissingData)
	}
	if _, err := g.call(ctx, confirmURL, map[string]string{
		"terminalId":               g.cfg.TerminalID,
		"retrievalReferenceNumber": rrn,
		"systemTraceAuditNumber":   params.Get("systemTraceAuditNumber"),
		"tokenIdentity":            tx.ID,
	}); err != nil {
		return nil, err
	}
	tx.ReferenceID = rrn
	details := kit.Params(params, "token", "responseCode", "retrievalReferenceNumber", "systemTraceAuditNumber",
		"acceptorId", "requestId", "paymentId", "amount", "maskedPan", "sha256OfPan")
	return &gopay.Receipt{Transaction: tx, Card: params.Get("maskedPan"), Details: details}, nil
}

type answer struct {
	ResponseCode kit.Text        `json:"responseCode"`
	Description  string          `json:"description"`
	Status       *bool           `json:"status"`
	Result       json.RawMessage `json:"result"`
}

// call posts to the API, and fails with the refusal of the gateway unless
// its answer has the response code 00.
func (g *Gateway) call(ctx context.Context, url string, body any) (*answer, error) {
	resp, err := g.http.JSON(ctx, http.MethodPost, url, nil, body)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.ResponseCode != "00" || a.Status != nil && !*a.Status {
		code := a.ResponseCode.String()
		return nil, &kit.Refusal{Code: code, Message: message(code, a.Description)}
	}
	return &a, nil
}

// message returns the message of the code, which may have a leading zero,
// else the message of the gateway.
func message(code, fallback string) string {
	if n, err := strconv.Atoi(code); err == nil {
		if m, ok := messages[strconv.Itoa(n)]; ok {
			return m
		}
	}
	return cmp.Or(fallback, "خطای ناشناخته ای رخ داده است.")
}

var messages = map[string]string{
	"5":   "از انجام تراکنش صرف نظر شد",
	"17":  "از انجام تراکنش صرف نظر شد",
	"3":   "پذیرنده فروشگاهی نامعتبر است",
	"64":  "مبلغ تراکنش نادرست است، جمع مبالغ تقسیم وجوه برابر مبلغ کل تراکنش نمی باشد",
	"94":  "تراکنش تکراری است",
	"25":  "تراکنش اصلی یافت نشد",
	"77":  "روز مالی تراکنش نا معتبر است",
	"63":  "کد اعتبار سنجی پیام نا معتبر است",
	"97":  "کد تولید کد اعتبار سنجی نا معتبر است",
	"30":  "فرمت پیام نادرست است",
	"86":  "شتاب در حال Sign Off است",
	"55":  "رمز کارت نادرست است",
	"40":  "عمل درخواستی پشتیبانی نمی شود",
	"57":  "انجام تراکنش مورد درخواست توسط پایانه انجام دهنده مجاز نمی باشد",
	"58":  "انجام تراکنش مورد درخواست توسط پایانه انجام دهنده مجاز نمی باشد",
	"96":  "قوانین سامانه نقض گردیده است ، خطای داخلی سامانه",
	"2":   "تراکنش قبلا برگشت شده است",
	"54":  "تاریخ انقضا کارت سررسید شده است",
	"62":  "کارت محدود شده است",
	"75":  "تعداد دفعات ورود رمز اشتباه از حد مجاز فراتر رفته است",
	"14":  "اطلاعات کارت صحیح نمی باشد",
	"51":  "موجودی حساب کافی نمی باشد",
	"56":  "اطلاعات کارت یافت نشد",
	"61":  "مبلغ تراکنش بیش از حد مجاز است",
	"65":  "تعداد دفعات انجام تراکنش بیش از حد مجاز است",
	"78":  "کارت فعال نیست",
	"79":  "حساب متصل به کارت بسته یا دارای اشکال است",
	"42":  "کارت یا حساب مبدا در وضعیت پذیرش نمی باشد",
	"31":  "عدم تطابق کد ملی خریدار با دارنده کارت",
	"98":  "سقف استفاده از رمز دوم ایستا به پایان رسیده است",
	"901": "درخواست نا معتبر است (Tokenization)",
	"902": "پارامترهای اضافی درخواست نامعتبر می باشد (Tokenization)",
	"903": "شناسه پرداخت نامعتبر می باشد (Tokenization)",
	"904": "اطلاعات مرتبط با قبض نا معتبر می باشد (Tokenization)",
	"905": "شناسه درخواست نامعتبر می باشد (Tokenization)",
	"906": "درخواست تاریخ گذشته است (Tokenization)",
	"907": "آدرس بازگشت نتیجه پرداخت نامعتبر می باشد (Tokenization)",
	"909": "پذیرنده نامعتبر می باشد (Tokenization)",
	"910": "پارامترهای مورد انتظار پرداخت تسهیمی تامین نگردیده است (Tokenization)",
	"911": "پارامترهای مورد انتظار پرداخت تسهیمی نا معتبر یا دارای اشکال می باشد (Tokenization)",
	"912": "تراکنش درخواستی برای پذیرنده فعال نیست (Tokenization)",
	"913": "تراکنش تسهیم برای پذیرنده فعال نیست (Tokenization)",
	"914": "آدرس آی پی دریافتی درخواست نا معتبر می باشد",
	"915": "شماره پایانه نامعتبر می باشد (Tokenization)",
	"916": "شماره پذیرنده نا معتبر می باشد (Tokenization)",
	"917": "نوع تراکنش اعلام شده در خواست نا معتبر می باشد (Tokenization)",
	"918": "پذیرنده فعال نیست (Tokenization)",
	"919": "مبالغ تسهیمی ارائه شده با توجه به قوانین حاکم بر وضعیت تسهیم پذیرنده ، نا معتبر است (Tokenization)",
	"920": "شناسه نشانه نامعتبر می باشد",
	"921": "شناسه نشانه نامعتبر و یا منقضی شده است",
	"922": "نقض امنیت درخواست (Tokenization)",
	"923": "ارسال شناسه پرداخت در تراکنش قبض مجاز نیست (Tokenization)",
	"928": "مبلغ مبادله شده نا معتبر می باشد (Tokenization)",
	"929": "شناسه پرداخت ارائه شده با توجه به الگوریتم متناظر نا معتبر می باشد (Tokenization)",
	"930": "کد ملی ارائه شده نا معتبر می باشد (Tokenization)",
}
