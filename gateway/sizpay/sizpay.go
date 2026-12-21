// Package sizpay is the gateway of Sizpay, https://sizpay.ir, through its
// SOAP service.
package sizpay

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
const Name = "sizpay"

const (
	serviceURL = "https://rt.sizpay.ir/KimiaIPGRouteService.asmx"
	namespace  = "https://rt.sizpay.ir"
	payURL     = "https://rt.sizpay.ir/Route/Payment"
)

// Config configures the gateway. All of its credentials but SignData are
// required.
type Config struct {
	MerchantID  string
	TerminalID  string
	Username    string
	Password    string
	SignData    string
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Sizpay.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Sizpay.
func New(cfg Config) (*Gateway, error) {
	if cfg.MerchantID == "" || cfg.TerminalID == "" || cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("sizpay: the config needs a merchant id, a terminal id, a username and a password")
	}
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

// call calls the operation, whose result is JSON, and decodes the result
// into fields. It fails with the refusal of the gateway unless the result
// code is 0.
func (g *Gateway) call(ctx context.Context, operation string, params ...soap.Param) (map[string]any, error) {
	answer, err := soap.Call(ctx, g.http, serviceURL, namespace+"/"+operation, soap.Request{
		Namespace: namespace, Operation: operation, Qualified: true, Params: params,
	})
	if err != nil {
		return nil, err
	}
	var fields map[string]any
	if err := kit.Decode([]byte(answer.Get(operation+"Result")), &fields); err != nil {
		return nil, errors.New("the result of the gateway is not JSON")
	}
	result := kit.Details(fields)
	if code := result["ResCod"]; code != "0" && code != "00" {
		return nil, &kit.Refusal{Code: code, Message: cmp.Or(result["Message"], "خطای ناشناخته رخ داده")}
	}
	return fields, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// order id and the invoice number of Sizpay are the order id of the
// transaction, and its extra information is the description.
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
	fields, err := g.call(ctx, "GetToken2",
		soap.Param{Name: "MerchantID", Value: g.cfg.MerchantID},
		soap.Param{Name: "TerminalID", Value: g.cfg.TerminalID},
		soap.Param{Name: "Amount", Value: strconv.FormatInt(rials, 10)},
		soap.Param{Name: "DocDate"},
		soap.Param{Name: "OrderID", Value: tx.OrderID},
		soap.Param{Name: "ReturnURL", Value: callback},
		soap.Param{Name: "ExtraInf", Value: inv.Description},
		soap.Param{Name: "InvoiceNo", Value: tx.OrderID},
		soap.Param{Name: "AppExtraInf"},
		soap.Param{Name: "SignData", Value: g.cfg.SignData},
		soap.Param{Name: "UserName", Value: g.cfg.Username},
		soap.Param{Name: "Password", Value: g.cfg.Password},
	)
	if err != nil {
		return nil, err
	}
	if tx.ID = kit.Details(fields)["Token"]; tx.ID == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodPost,
		URL:    payURL,
		Fields: map[string]string{"MerchantID": g.cfg.MerchantID, "TerminalID": g.cfg.TerminalID, "Token": tx.ID, "SignData": g.cfg.SignData},
	}}, nil
}

// Verify confirms the payment. The callback has the parameters ResCod and
// Token. The order and the amount that Sizpay confirms must be those of
// the transaction.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if code := params.Get("ResCod"); code != "0" && code != "00" {
		return nil, &kit.Refusal{Code: code, Message: "پرداخت توسط کاربر لغو شد", Err: gopay.ErrNotPaid}
	}
	if err := kit.SameID(params, "Token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	fields, err := g.call(ctx, "Confirm2",
		soap.Param{Name: "MerchantID", Value: g.cfg.MerchantID},
		soap.Param{Name: "TerminalID", Value: g.cfg.TerminalID},
		soap.Param{Name: "UserName", Value: g.cfg.Username},
		soap.Param{Name: "Password", Value: g.cfg.Password},
		soap.Param{Name: "Token", Value: tx.ID},
		soap.Param{Name: "SignData", Value: g.cfg.SignData},
	)
	if err != nil {
		return nil, err
	}
	details := kit.Details(fields)
	if orderID := details["OrderID"]; orderID != "" && orderID != tx.OrderID {
		return nil, &kit.Refusal{Message: "the payment is of another order", Err: gopay.ErrMismatch}
	}
	if amount, err := strconv.ParseInt(details["Amount"], 10, 64); err == nil && amount != rials {
		return nil, &kit.Refusal{Message: "the payment is of another amount", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = details["RefNo"]
	return &gopay.Receipt{Transaction: tx, Card: details["CardNo"], Details: details}, nil
}
