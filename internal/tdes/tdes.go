// Package tdes signs the requests of the gateways of the Sadad protocol,
// with triple DES in ECB mode and PKCS#7 padding.
package tdes

import (
	"bytes"
	"crypto/cipher"
	"crypto/des"
	"encoding/base64"
	"fmt"
)

// Signer signs with a triple DES key.
type Signer struct {
	block cipher.Block
}

// New returns a signer of the key, a base64 encoded triple DES key.
func New(key string) (*Signer, error) {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return nil, fmt.Errorf("the key is not base64: %w", err)
	}
	block, err := des.NewTripleDESCipher(raw)
	if err != nil {
		return nil, fmt.Errorf("the key is no triple DES key: %w", err)
	}
	return &Signer{block: block}, nil
}

// Sign returns text encrypted, in base64.
func (s *Signer) Sign(text string) string {
	size := s.block.BlockSize()
	padding := size - len(text)%size
	data := append([]byte(text), bytes.Repeat([]byte{byte(padding)}, padding)...)
	for i := 0; i < len(data); i += size {
		s.block.Encrypt(data[i:i+size], data[i:i+size])
	}
	return base64.StdEncoding.EncodeToString(data)
}
