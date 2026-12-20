package tdes_test

import (
	"encoding/base64"
	"testing"

	"github.com/shetabit/gopay/internal/tdes"
)

var key = base64.StdEncoding.EncodeToString([]byte("123456789012345678901234"))

func TestSign(t *testing.T) {
	signer, err := tdes.New(key)
	if err != nil {
		t.Fatal(err)
	}

	// openssl enc -des-ede3 -K <key in hex> -nosalt | base64
	if got := signer.Sign("terminal-1;42;15000"); got != "8fAo+mG40x7YMLFLfcGotEuXvRcQEl/9" {
		t.Errorf("Sign = %s", got)
	}
	// a whole block of padding
	if got := signer.Sign("12345678"); len(got) != 24 {
		t.Errorf("Sign of a block = %s, want two blocks", got)
	}
}

func TestNewRefusesInvalidKeys(t *testing.T) {
	for _, key := range []string{"", "not base64!", base64.StdEncoding.EncodeToString([]byte("short"))} {
		if _, err := tdes.New(key); err == nil {
			t.Errorf("New(%q): no error", key)
		}
	}
}
