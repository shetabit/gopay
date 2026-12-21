package gopay_test

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
)

// basic is a gateway that only purchases and verifies. It records the
// operations it makes.
type basic struct {
	name  string
	calls []string
}

func (g *basic) Name() string { return g.name }

func (g *basic) Purchase(_ context.Context, inv gopay.Invoice) (*gopay.Checkout, error) {
	g.calls = append(g.calls, "purchase "+inv.OrderID)
	return &gopay.Checkout{Transaction: gopay.Transaction{Gateway: g.name, ID: "T1", OrderID: inv.OrderID, Amount: inv.Amount}}, nil
}

func (g *basic) Verify(_ context.Context, tx gopay.Transaction, params url.Values) (*gopay.Receipt, error) {
	return g.do("verify", tx, params.Encode()), nil
}

// do records the operation op on tx, and returns its receipt.
func (g *basic) do(op string, tx gopay.Transaction, args ...string) *gopay.Receipt {
	g.calls = append(g.calls, strings.Join(append([]string{op, tx.ID}, args...), " "))
	return &gopay.Receipt{Transaction: tx, Details: map[string]string{"op": op}}
}

// full is a gateway that makes every operation.
type full struct{ basic }

func (g *full) Inquire(_ context.Context, tx gopay.Transaction) (*gopay.Inquiry, error) {
	g.do("inquire", tx)
	return &gopay.Inquiry{Gateway: g.name, Status: gopay.StatusVerified}, nil
}

func (g *full) CheckEligibility(_ context.Context, inv gopay.Invoice) (*gopay.Eligibility, error) {
	g.calls = append(g.calls, "check eligibility "+inv.OrderID)
	return &gopay.Eligibility{Gateway: g.name, Eligible: true}, nil
}

func (g *full) Settle(_ context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.do("settle", tx), nil
}

func (g *full) Cancel(_ context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.do("cancel", tx), nil
}

func (g *full) Refund(_ context.Context, tx gopay.Transaction) (*gopay.Receipt, error) {
	return g.do("refund", tx), nil
}

func (g *full) RefundPartially(_ context.Context, tx gopay.Transaction, amount gopay.Money) (*gopay.Receipt, error) {
	return g.do("refund partially", tx, amount.String()), nil
}

func (g *full) Update(_ context.Context, tx gopay.Transaction, inv gopay.Invoice) (*gopay.Receipt, error) {
	return g.do("update", tx, inv.Amount.String()), nil
}

var (
	invoice = gopay.Invoice{Amount: gopay.Tomans(1000), OrderID: "42"}
	payment = gopay.Transaction{Gateway: "full", ID: "T1", OrderID: "42", Amount: gopay.Tomans(1000)}

	allOps = []gopay.Op{
		gopay.OpPurchase, gopay.OpVerify, gopay.OpInquire, gopay.OpCheckEligibility, gopay.OpSettle,
		gopay.OpCancel, gopay.OpRefund, gopay.OpRefundPartially, gopay.OpUpdate,
	}
)

// operations makes every operation through the driver, on tx, and returns
// their errors by operation.
func operations(d gopay.Driver, tx gopay.Transaction) map[gopay.Op]error {
	ctx := context.Background()
	errs := map[gopay.Op]error{}
	_, errs[gopay.OpPurchase] = d.Purchase(ctx, invoice)
	_, errs[gopay.OpVerify] = d.Verify(ctx, tx, url.Values{"id": {"T1"}})
	_, errs[gopay.OpInquire] = d.Inquire(ctx, tx)
	_, errs[gopay.OpCheckEligibility] = d.CheckEligibility(ctx, invoice)
	_, errs[gopay.OpSettle] = d.Settle(ctx, tx)
	_, errs[gopay.OpCancel] = d.Cancel(ctx, tx)
	_, errs[gopay.OpRefund] = d.Refund(ctx, tx)
	_, errs[gopay.OpRefundPartially] = d.RefundPartially(ctx, tx, gopay.Tomans(500))
	_, errs[gopay.OpUpdate] = d.Update(ctx, tx, invoice)
	return errs
}

// checkError fails the test unless err is the *gopay.Error of op of the
// gateway, and wraps want.
func checkError(t *testing.T, err error, gateway string, op gopay.Op, want error) {
	t.Helper()
	var e *gopay.Error
	if !errors.As(err, &e) || e.Gateway != gateway || e.Op != op || !errors.Is(err, want) {
		t.Errorf("%s: error = %v, want a %s error of %s that wraps %v", op, err, op, gateway, want)
	}
}

func newDirector(t *testing.T, gateways ...gopay.Gateway) *gopay.Director {
	t.Helper()
	director, err := gopay.NewDirector(gateways...)
	if err != nil {
		t.Fatal(err)
	}
	return director
}

func TestViaChoosesTheGatewayByItsName(t *testing.T) {
	a, b := &basic{name: "a"}, &basic{name: "b"}
	director := newDirector(t, a, b)

	checkout, err := director.Via("b").Purchase(context.Background(), invoice)
	if err != nil {
		t.Fatal(err)
	}

	if checkout.Transaction.Gateway != "b" || len(a.calls) != 0 || !reflect.DeepEqual(b.calls, []string{"purchase 42"}) {
		t.Errorf("checkout = %+v; calls of a = %q, of b = %q", checkout, a.calls, b.calls)
	}
	if name := director.Via("a").Name(); name != "a" {
		t.Errorf("Name() = %q, want a", name)
	}
}

func TestDriverMakesEveryOperationOfItsGateway(t *testing.T) {
	g := &full{basic{name: "full"}}
	driver := newDirector(t, g).Via("full")

	for op, err := range operations(driver, payment) {
		if err != nil {
			t.Errorf("%s: %v", op, err)
		}
	}

	want := []string{
		"purchase 42", "verify T1 id=T1", "inquire T1", "check eligibility 42", "settle T1", "cancel T1",
		"refund T1", "refund partially T1 5000 IRR", "update T1 10000 IRR",
	}
	if !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls = %q\nwant %q", g.calls, want)
	}
}

func TestDriverReturnsWhatItsGatewayReturns(t *testing.T) {
	driver := newDirector(t, &full{basic{name: "full"}}).Via("full")
	ctx := context.Background()

	receipt, err := driver.Settle(ctx, payment)
	if err != nil || receipt.Details["op"] != "settle" || receipt.Transaction != payment {
		t.Errorf("Settle = %+v, %v", receipt, err)
	}
	inquiry, err := driver.Inquire(ctx, payment)
	if err != nil || inquiry.Status != gopay.StatusVerified {
		t.Errorf("Inquire = %+v, %v", inquiry, err)
	}
}

func TestDriverTakesATransactionWithoutAGateway(t *testing.T) {
	driver := newDirector(t, &full{basic{name: "full"}}).Via("full")
	tx := payment
	tx.Gateway = ""

	for op, err := range operations(driver, tx) {
		if err != nil {
			t.Errorf("%s: %v", op, err)
		}
	}
}

func TestDriverFailsWithErrUnsupported(t *testing.T) {
	g := &basic{name: "basic"}
	tx := payment
	tx.Gateway = "basic"

	for op, err := range operations(newDirector(t, g).Via("basic"), tx) {
		if op == gopay.OpPurchase || op == gopay.OpVerify {
			if err != nil {
				t.Errorf("%s: %v", op, err)
			}
			continue
		}
		checkError(t, err, "basic", op, errors.ErrUnsupported)
	}
	if want := []string{"purchase 42", "verify T1 id=T1"}; !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls = %q, want %q", g.calls, want)
	}
}

func TestDriverRefusesATransactionOfAnotherGateway(t *testing.T) {
	g := &full{basic{name: "full"}}
	tx := payment
	tx.Gateway = "zarinpal"

	for op, err := range operations(newDirector(t, g).Via("full"), tx) {
		if op == gopay.OpPurchase || op == gopay.OpCheckEligibility {
			if err != nil {
				t.Errorf("%s, which takes no transaction: %v", op, err)
			}
			continue
		}
		checkError(t, err, "full", op, gopay.ErrMismatch)
	}
	if want := []string{"purchase 42", "check eligibility 42"}; !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls = %q, want %q", g.calls, want)
	}
}

func TestViaAnUnknownGateway(t *testing.T) {
	g := &full{basic{name: "full"}}
	driver := newDirector(t, g).Via("zarinpal")

	for op, err := range operations(driver, payment) {
		checkError(t, err, "zarinpal", op, gopay.ErrUnknownGateway)
	}
	if len(g.calls) != 0 || driver.Name() != "zarinpal" {
		t.Errorf("calls = %q, Name() = %q", g.calls, driver.Name())
	}
}

func TestSupports(t *testing.T) {
	director := newDirector(t, &basic{name: "basic"}, &full{basic{name: "full"}})

	for _, op := range allOps {
		if got, want := director.Via("basic").Supports(op), op == gopay.OpPurchase || op == gopay.OpVerify; got != want {
			t.Errorf("Supports(%s) of a gateway that only purchases and verifies = %t", op, got)
		}
		if !director.Via("full").Supports(op) {
			t.Errorf("Supports(%s) of a gateway that makes every operation = false", op)
		}
		if director.Via("zarinpal").Supports(op) {
			t.Errorf("Supports(%s) of an unknown gateway = true", op)
		}
	}
	if director.Via("full").Supports("pay") {
		t.Error("Supports(pay) = true, for an operation gopay does not have")
	}
}

func TestNewDirectorRefusesGatewaysItCannotTellApart(t *testing.T) {
	for name, gateways := range map[string][]gopay.Gateway{
		"a nil gateway":     {&basic{name: "a"}, nil},
		"a gateway unnamed": {&basic{}},
		"two of a name":     {&basic{name: "a"}, &full{basic{name: "a"}}},
	} {
		if _, err := gopay.NewDirector(gateways...); err == nil {
			t.Errorf("NewDirector of %s: no error", name)
		}
	}
}

// A driver has every operation.
var (
	_ gopay.Gateway            = gopay.Driver{}
	_ gopay.Inquirer           = gopay.Driver{}
	_ gopay.EligibilityChecker = gopay.Driver{}
	_ gopay.Settler            = gopay.Driver{}
	_ gopay.Canceler           = gopay.Driver{}
	_ gopay.Refunder           = gopay.Driver{}
	_ gopay.PartialRefunder    = gopay.Driver{}
	_ gopay.Updater            = gopay.Driver{}
)
