// Package integrations connects the store with the external accounts its
// owners authorize: Mercado Libre (read only) and Meta.
package integrations

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
)

// vault encrypts the credentials at rest. The provider name is authenticated
// too: a value copied to another row does not open.
type vault struct{ aead cipher.AEAD }

func newVault(encodedKey string) (vault, error) {
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil || len(key) != 32 {
		return vault{}, errors.New("the integrations encryption key is not valid")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return vault{}, err
	}
	aead, err := cipher.NewGCM(block)
	return vault{aead}, err
}

func (v vault) seal(provider, value string) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return v.aead.Seal(nonce, nonce, []byte(value), []byte(provider)), nil
}

func (v vault) open(provider string, sealed []byte) (string, error) {
	if len(sealed) < v.aead.NonceSize() {
		return "", errors.New("invalid stored credential")
	}
	value, err := v.aead.Open(nil, sealed[:v.aead.NonceSize()], sealed[v.aead.NonceSize():], []byte(provider))
	return string(value), err
}
