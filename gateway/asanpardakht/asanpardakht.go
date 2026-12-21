// Package asanpardakht is the gateway of Asan Pardakht, https://asanpardakht.ir,
// through its REST API.
package asanpardakht

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "asanpardakht"

const (
	apiURL = "https://ipgrest.asanpardakht.ir/v1/"
	payURL = "https://asan.shaparak.ir"
)

// Config configures the gateway. All of its credentials are required.
type Config struct {
	Username         string
	Password         string
	MerchantConfigID int64
	CallbackURL      string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient       *http.Client
}

// Gateway is the gateway of Asan Pardakht.
type Gateway struct {
	cfg    Config
	header http.Header
	http   httpx.Client
}

// New returns the gateway of Asan Pardakht.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" || cfg.MerchantConfigID == 0 {
		return nil, errors.New("asanpardakht: the config needs a username, a password and a merchant config id")
	}
	header := http.Header{"usr": {cfg.Username}, "pwd": {cfg.Password}}
	return &Gateway{cfg: cfg, header: header, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type tokenRequest struct {
	ServiceTypeID           int    `json:"serviceTypeId"`
	MerchantConfigurationID int64  `json:"merchantConfigurationId"`
	LocalInvoiceID          int64  `json:"localInvoiceId"`
	AmountInRials           int64  `json:"amountInRials"`
	LocalDate               string `json:"localDate"`
	CallbackURL             string `json:"callbackURL"`
	PaymentID               string `json:"paymentId"`
	AdditionalData          string `json:"additionalData"`
}

// Purchase registers the payment and sends the payer to the gateway. The id
// of the transaction is the local invoice id that Asan Pardakht knows the
// payment by.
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
	var localDate string
	if err := g.call(ctx, http.MethodGet, "Time", nil, &localDate); err != nil {
		return nil, err
	}
	tx := gopay.Transaction{Gateway: Name, ID: kit.RandomNumber(15), OrderID: kit.OrderID(inv), Amount: inv.Amount}
	invoiceID, _ := strconv.ParseInt(tx.ID, 10, 64)
	separator := "?"
	if strings.Contains(callback, "?") {
		separator = "&"
	}
	var token string
	if err := g.call(ctx, http.MethodPost, "Token", tokenRequest{
		ServiceTypeID:           1,
		MerchantConfigurationID: g.cfg.MerchantConfigID,
		LocalInvoiceID:          invoiceID,
		AmountInRials:           rials,
		LocalDate:               localDate,
		CallbackURL:             callback + separator + url.Values{"invoice": {tx.ID}}.Encode(),
		PaymentID:               "0",
	}, &token); err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	fields := map[string]string{"RefID": token}
	if inv.Payer.Mobile != "" {
		fields["mobileap"] = kit.Mobile(inv.Payer.Mobile)
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{Method: http.MethodPost, URL: payURL, Fields: fields}}, nil
}

type operation struct {
	MerchantConfigurationID int64 `json:"merchantConfigurationId"`
	PayGateTranID           int64 `json:"payGateTranId"`
}

// Verify confirms the payment, and settles it. The callback has the
// parameter invoice. The payment is verified even if the settlement fails:
// the receipt tells the settlement in its detail settlement, "done" or why
// it failed.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "invoice", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	var result struct {
		CardNumber    string   `json:"cardNumber"`
		Amount        kit.Text `json:"amount"`
		PayGateTranID kit.Text `json:"payGateTranID"`
	}
	query := url.Values{"merchantConfigurationId": {strconv.FormatInt(g.cfg.MerchantConfigID, 10)}, "localInvoiceId": {tx.ID}}
	var fields map[string]any
	err := g.call(ctx, http.MethodGet, "TranResult?"+query.Encode(), nil, &fields, &result)
	var refusal *kit.Refusal
	if errors.As(err, &refusal) && refusal.Code == "472" {
		refusal.Err = gopay.ErrNotPaid
	}
	if err != nil {
		return nil, err
	}
	if rials, _ := kit.Rials(tx.Amount); result.Amount != "" && result.Amount.String() != strconv.FormatInt(rials, 10) {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tranID, err := strconv.ParseInt(result.PayGateTranID.String(), 10, 64)
	if err != nil {
		return nil, errors.New("the answer of the gateway has no transaction id")
	}
	body := operation{MerchantConfigurationID: g.cfg.MerchantConfigID, PayGateTranID: tranID}
	if err := g.call(ctx, http.MethodPost, "Verify", body, nil); err != nil {
		return nil, err
	}
	details := kit.Details(fields)
	details["settlement"] = "done"
	if err := g.call(ctx, http.MethodPost, "Settlement", body, nil); err != nil {
		details["settlement"] = err.Error()
	}
	tx.ReferenceID = result.PayGateTranID.String()
	return &gopay.Receipt{Transaction: tx, Card: result.CardNumber, Details: details}, nil
}

// Cancel cancels the verified payment, which needs its ReferenceID.
func (g *Gateway) Cancel(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.operate(ctx, tx, "Cancel")
	return receipt, kit.Wrap(Name, gopay.OpCancel, err)
}

// Refund reverses the payment, which needs its ReferenceID: Asan Pardakht
// gives the payer back its whole amount.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.operate(ctx, tx, "Reverse")
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

func (g *Gateway) operate(ctx context.Context, tx gopay.Transaction, path string) (*gopay.Receipt, error) {
	tranID, err := strconv.ParseInt(tx.ReferenceID, 10, 64)
	if err != nil {
		return nil, &kit.Refusal{Message: "the transaction has no reference of Asan Pardakht", Err: gopay.ErrMissingData}
	}
	var fields map[string]any
	if err := g.call(ctx, http.MethodPost, path, operation{MerchantConfigurationID: g.cfg.MerchantConfigID, PayGateTranID: tranID}, &fields); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx, Details: kit.Details(fields)}, nil
}

// call calls the API, and decodes its answer into each of vs. It fails with
// the refusal of the gateway unless it answers with 200 OK.
func (g *Gateway) call(ctx context.Context, method, path string, body any, vs ...any) error {
	var (
		resp *httpx.Response
		err  error
	)
	if body == nil {
		resp, err = g.http.Do(ctx, method, apiURL+path, g.header, nil)
	} else {
		resp, err = g.http.JSON(ctx, method, apiURL+path, g.header, body)
	}
	if err != nil {
		return err
	}
	if resp.Status != http.StatusOK {
		code := strconv.Itoa(resp.Status)
		return &kit.Refusal{Code: code, Message: message(code)}
	}
	for _, v := range vs {
		if v == nil {
			continue
		}
		if err := resp.Decode(v); err != nil {
			return err
		}
	}
	return nil
}

func message(code string) string {
	if m, ok := messages[code]; ok {
		return m
	}
	return "خطای ناشناخته ای رخ داده است."
}

var messages = map[string]string{
	"400": "bad request",
	"401": "unauthorized. probably wrong or unsent header(s)",
	"471": "identity not trusted to proceed",
	"472": "no records found",
	"473": "invalid merchant username or password",
	"474": "invalid incoming request machine ip. check response body to see your actual public IP address",
	"475": "invoice identifier is not a number",
	"476": "request amount is not a number",
	"477": "request local date length is invalid",
	"478": "request local date is not in valid format",
	"479": "invalid service type id",
	"480": "invalid payer id",
	"481": "incorrect settlement description format",
	"482": "settlement slices does not match total amount",
	"483": "unregistered iban",
	"484": "internal error for other reasons",
	"485": "invalid local date",
	"486": "amount not in range",
	"487": "service not found or not available for merchant",
	"488": "invalid default callback",
	"489": "duplicate local invoice id",
	"490": "merchant disabled or misconfigured",
	"491": "too many settlement destinations",
	"492": "unprocessable request",
	"493": "error processing special request for other reasons like business restrictions",
	"494": "invalid payment_id for governmental payment",
	"495": "invalid referenceId in additionalData",
	"496": "invalid json in additionalData",
	"497": "invalid payment_id location",
	"571": "misconfiguration OR not yet processed",
	"572": "misconfiguration OR transaction status undetermined",
	"573": "misconfiguraed valid ips for configuration OR unable to request for verification due to an internal error",
	"574": "internal error in uthorization",
	"575": "no valid ibans found for merchant",
	"576": "internal error",
	"577": "internal error",
	"578": "no default sharing is defined for merchant",
	"579": "cant submit ibans with default sharing endpoint",
	"580": "error processing special request",
}
