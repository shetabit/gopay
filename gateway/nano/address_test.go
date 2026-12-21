package nano_test

import (
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/gateway/nano"
)

// The vector of xno-binding v1, option C: order-0001, paid with 0.05 XNO to
// the burn account.
const (
	burn           = "nano_1111111111111111111111111111111111111111111111111111hifc8npp"
	priceRaw       = "50000000000000000000000000000"
	order          = "order-0001"
	representative = "nano_33q9dassq66es6mcay83n5kypqgpzjikr9bkc9ope9xch1borfphgehj4ozj"
	payer          = "nano_3t6k35gi95xu6tergt6p69ck76ogmitsa8mnijtpxm9fkcm736xtoncuohr3"
)

var price = gopay.Money{Value: 50000, Currency: gopay.XNO}

func TestAnAccountRoundTripsThroughItsPublicKey(t *testing.T) {
	for address, key := range map[string]string{
		burn: strings.Repeat("00", 32),
		// The example of the account_key action of the RPC of Nano.
		"nano_1e5aqegc1jb7qe964u4adzmcezyo6o146zb8hm6dft8tkp79za3sxwjym5rx": "3068BB1CA04525BB0E416C485FE6A67FD52540227D267CC8B6E8DA958A7FA039",
	} {
		got, err := nano.PublicKey(address)
		if err != nil || strings.ToUpper(hex.EncodeToString(got[:])) != key {
			t.Errorf("PublicKey(%s) = %x, %v, want %s", address, got, err, key)
		}
		if a := nano.Account(got); a != address {
			t.Errorf("Account(%x) = %s, want %s", got, a, address)
		}
	}
}

func TestThePublicKeyOfTheXrbFormIsTheSame(t *testing.T) {
	nanoKey, _ := nano.PublicKey(burn)
	xrbKey, err := nano.PublicKey("xrb_" + strings.TrimPrefix(burn, "nano_"))
	if err != nil || xrbKey != nanoKey {
		t.Errorf("the key of the xrb_ form = %x, %v, want %x", xrbKey, err, nanoKey)
	}
}

func TestAMalformedAccountHasNoPublicKey(t *testing.T) {
	for _, address := range []string{
		"nano_1111111111111111111111111111111111111111111111111111hifc8npq", // a wrong checksum
		"nano_111",
		"",
		"ban_1111111111111111111111111111111111111111111111111111hifc8npp",
		"nano_2111111111111111111111111111111111111111111111111111hifc8npp", // a first character other than 1 or 3
	} {
		if key, err := nano.PublicKey(address); err == nil {
			t.Errorf("PublicKey(%q) = %x, want an error", address, key)
		}
	}
}

func TestRaw(t *testing.T) {
	for money, want := range map[gopay.Money]string{
		price:                                   priceRaw,
		{Value: 1_000_000, Currency: gopay.XNO}: "1" + strings.Repeat("0", 30),
		{Value: 1, Currency: gopay.XNO}:         "1" + strings.Repeat("0", 24),
		{Value: 133_248_297_000_000, Currency: gopay.XNO}: "133248297" + strings.Repeat("0", 30),
	} {
		if got, err := nano.Raw(money); err != nil || got != want {
			t.Errorf("Raw(%v) = %s, %v, want %s", money, got, err, want)
		}
	}
	for _, money := range []gopay.Money{{Value: 0, Currency: gopay.XNO}, {Value: -1, Currency: gopay.XNO}, gopay.Rials(1000)} {
		if _, err := nano.Raw(money); !errors.Is(err, gopay.ErrInvalidAmount) {
			t.Errorf("Raw(%v): error = %v, want %v", money, err, gopay.ErrInvalidAmount)
		}
	}
}

func TestTheRepresentativeReproducesThePublishedVector(t *testing.T) {
	if got := nano.Representative(order, burn, priceRaw); got != representative {
		t.Errorf("Representative = %s, want %s", got, representative)
	}
	if got := nano.Representative("order-0002", burn, priceRaw); got == representative {
		t.Error("another order gives the same representative")
	}
	if got := nano.Representative(order, burn, "50000000000000000000000000001"); got == representative {
		t.Error("another amount gives the same representative")
	}
}
