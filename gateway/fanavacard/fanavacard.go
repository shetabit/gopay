// Package fanavacard is the gateway of Fanava Card, https://fanavacard.ir.
//
// Fanava's servers have needed old TLS ciphers: if the handshake fails,
// give the gateway an HTTPClient whose TLS config allows them.
package fanavacard

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/httpx"
	"github.com/shetabit/gopay/internal/kit"
)

// Name is the name of the gateway.
const Name = "fanavacard"

// Config configures the gateway.
type Config struct {
	BaseURL     string // empty means https://fcp.shaparak.ir
	Username    string // required
	Password    string // required
	CallbackURL string // where the gateway sends the payer back to, unless the invoice has its own
	HTTPClient  *http.Client
}

// Gateway is the gateway of Fanava Card.
type Gateway struct {
	cfg  Config
	http httpx.Client
}

// New returns the gateway of Fanava Card.
func New(cfg Config) (*Gateway, error) {
	if cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("fanavacard: the config needs a username and a password")
	}
	cfg.BaseURL = strings.TrimRight(cmp.Or(cfg.BaseURL, "https://fcp.shaparak.ir"), "/")
	return &Gateway{cfg: cfg, http: httpx.Client{HTTP: cfg.HTTPClient}}, nil
}

// Name returns the name of the gateway, [Name].
func (*Gateway) Name() string { return Name }

type wsContext struct {
	UserID   string `json:"UserId"`
	Password string `json:"Password"`
}

type answer struct {
	Result string   `json:"Result"`
	Token  string   `json:"Token"`
	Amount kit.Text `json:"Amount"`
}

// call posts to the merchant transaction service, and fails with the
// refusal of the gateway unless its result is erSucceed.
func (g *Gateway) call(ctx context.Context, operation string, body map[string]any) (*answer, error) {
	body["WSContext"] = wsContext{UserID: g.cfg.Username, Password: g.cfg.Password}
	resp, err := g.http.JSON(ctx, http.MethodPost, g.cfg.BaseURL+"/ref-payment/RestServices/mts/"+operation+"/", nil, body)
	if err != nil {
		return nil, err
	}
	var a answer
	if err := resp.Decode(&a); err != nil {
		return nil, err
	}
	if a.Result != "erSucceed" {
		return nil, &kit.Refusal{Code: a.Result, Message: "the gateway refused the request"}
	}
	return &a, nil
}

// Purchase registers the payment and sends the payer to the gateway. The
// reservation number of Fanava is the order id of the transaction.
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
	a, err := g.call(ctx, "generateTokenWithNoSign", map[string]any{
		"TransType": "EN_GOODS", "ReserveNum": tx.OrderID, "Amount": rials, "RedirectUrl": callback,
	})
	if err != nil {
		return nil, err
	}
	if a.Token == "" {
		return nil, errors.New("the answer of the gateway has no token")
	}
	tx.ID = a.Token
	return &gopay.Checkout{Transaction: tx, Redirect: gopay.Redirect{
		Method: http.MethodPost,
		URL:    g.cfg.BaseURL + "/_ipgw_//payment/",
		Fields: map[string]string{"token": tx.ID, "language": "fa"},
	}}, nil
}

// Verify confirms the payment, and reverses it if Fanava confirms another
// amount. The callback has the parameters token, ResNum, RefNum and
// transactionAmount. The reference id of the receipt is RefNum.
func (g *Gateway) Verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	receipt, err := g.verify(ctx, tx, params)
	return receipt, kit.Wrap(Name, gopay.OpVerify, err)
}

func (g *Gateway) verify(ctx context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	if err := kit.SameID(params, "token", tx.ID); err != nil {
		return nil, err
	}
	if err := kit.SameID(params, "ResNum", tx.OrderID); err != nil {
		return nil, err
	}
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	rials, err := kit.Rials(tx.Amount)
	if err != nil {
		return nil, err
	}
	amount := strconv.FormatInt(rials, 10)
	switch paid := params.Get("transactionAmount"); paid {
	case amount:
	case "":
		return nil, fmt.Errorf("%w: the callback has no transactionAmount", gopay.ErrMissingData)
	default:
		return nil, &kit.Refusal{Message: "مبلغ تراکنش با مبلغ فاکتور مطابقت ندارد", Err: gopay.ErrMismatch}
	}
	tx.ReferenceID = params.Get("RefNum")
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the callback has no RefNum", gopay.ErrMissingData)
	}
	a, err := g.call(ctx, "verifyMerchantTrans", reference(tx))
	if err != nil {
		return nil, err
	}
	if a.Amount.String() != amount {
		_, _ = g.call(ctx, "reverseMerchantTrans", reference(tx))
		return nil, &kit.Refusal{Message: "مبلغ تراکنش برگشت داده شد", Err: gopay.ErrMismatch}
	}
	details := kit.Params(params, "token", "ResNum", "RefNum", "CustomerRefNum", "CardMaskPan", "transactionAmount", "emailAddress", "mobileNo")
	return &gopay.Receipt{Transaction: tx, Card: params.Get("CardMaskPan"), Details: details}, nil
}

// Refund reverses the verified payment, which needs its ReferenceID: Fanava
// gives the payer back its whole amount.
func (g *Gateway) Refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	receipt, err := g.refund(ctx, tx)
	return receipt, kit.Wrap(Name, gopay.OpRefund, err)
}

func (g *Gateway) refund(ctx context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	if err := kit.RequireID(tx); err != nil {
		return nil, err
	}
	if tx.ReferenceID == "" {
		return nil, fmt.Errorf("%w: the transaction has no RefNum", gopay.ErrMissingData)
	}
	if _, err := g.call(ctx, "reverseMerchantTrans", reference(tx)); err != nil {
		return nil, err
	}
	return &gopay.Receipt{Transaction: tx}, nil
}

// reference returns the fields that name the payment of the transaction.
func reference(tx gopay.Transaction) map[string]any {
	return map[string]any{"Token": tx.ID, "RefNum": tx.ReferenceID}
}
