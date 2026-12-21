package nano

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/blake2b"

	"github.com/shetabit/gopay"
	"github.com/shetabit/gopay/internal/kit"
)

// alphabet is the base32 alphabet of the accounts of Nano.
const alphabet = "13456789abcdefghijkmnopqrstuwxyz"

var accountPattern = regexp.MustCompile(`^(?:nano|xrb)_([13][13-9a-km-uw-z]{59})$`)

// publicKey returns the public key of the account. An account is nano_ or
// xrb_, then the key and its checksum in the base32 alphabet of Nano.
func publicKey(address string) ([32]byte, error) {
	m := accountPattern.FindStringSubmatch(address)
	if m == nil {
		return [32]byte{}, errors.New("not a Nano account")
	}
	// The 60 characters carry 300 bits: 4 bits of padding, the 256 bits of
	// the key and the 40 bits of its checksum.
	n := new(big.Int)
	for _, c := range m[1] {
		n.Lsh(n, 5).Or(n, big.NewInt(int64(strings.IndexRune(alphabet, c))))
	}
	var data [37]byte
	n.FillBytes(data[:])
	key := [32]byte(data[:32])
	if checksum(key) != [5]byte(data[32:]) {
		return [32]byte{}, errors.New("the checksum of the Nano account does not match")
	}
	return key, nil
}

// account returns the nano_ account of the public key.
func account(key [32]byte) string {
	sum := checksum(key)
	n := new(big.Int).SetBytes(append(key[:], sum[:]...))
	var b [60]byte
	digit := new(big.Int)
	for i := len(b) - 1; i >= 0; i-- {
		b[i] = alphabet[digit.And(n, big.NewInt(31)).Int64()]
		n.Rsh(n, 5)
	}
	return "nano_" + string(b[:])
}

// checksum returns the checksum of the public key in an account: its
// BLAKE2b hash of 5 bytes, reversed.
func checksum(key [32]byte) [5]byte {
	h, err := blake2b.New(5, nil)
	if err != nil {
		panic(err) // 5 bytes and no key are valid
	}
	h.Write(key[:])
	var sum [5]byte
	for i, b := range h.Sum(nil) {
		sum[len(sum)-1-i] = b
	}
	return sum
}

// sameAccount tells whether both are valid accounts of the same key, so
// that the nano_ and the xrb_ forms of an account match.
func sameAccount(a, b string) bool {
	keyA, errA := publicKey(a)
	keyB, errB := publicKey(b)
	return errA == nil && errB == nil && keyA == keyB
}

// raw returns the amount in raw, the unit of the ledger: 10^-30 XNO, so
// 10^24 raw for each millionth of XNO.
func raw(m gopay.Money) (string, error) {
	if m.Currency != gopay.XNO {
		return "", fmt.Errorf("%w: %v is not in XNO", gopay.ErrInvalidAmount, m)
	}
	if err := kit.Positive(m); err != nil {
		return "", err
	}
	return strconv.FormatInt(m.Value, 10) + strings.Repeat("0", 30-gopay.XNO.Exponent()), nil
}

// representative returns the representative that binds a send to the
// order: the commitment of xno-binding v1, option C, to the order, the
// account and the price in raw, as an account.
func representative(orderID, payTo, price string) string {
	return account(sha256.Sum256([]byte("xno-binding/v1/rep|" + orderID + "|" + payTo + "|" + price)))
}
