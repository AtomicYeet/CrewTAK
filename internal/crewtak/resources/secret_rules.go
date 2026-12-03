package resources

// Rules for Passwords & PINs blocks under Resources: communal department
// passwords and PIN codes. Standard library only so they're easy to test.
// Keep in step with the frontend's src/crewtak/passwords.js.
//
// The password / PIN is stored encrypted (AES-256-GCM). The key is made from
// the server's JWT secret, which lives in the config folder rather than next
// to the database, so a copy of the database alone doesn't give the
// passwords away. If the JWT secret is ever changed, stored passwords can't
// be read any more and have to be typed in again.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	maxSecretTitle    = 100
	maxSecretUsername = 150
	maxSecretValue    = 200
	maxSecretNotes    = 300
)

type secretFields struct {
	Title    string `json:"title"`
	Username string `json:"username"`
	// Secret is the password or PIN. Empty when editing = keep the current one.
	Secret string `json:"secret"`
	Notes  string `json:"notes"`
}

// normalizeSecret tidies and checks an entry. creating: a password / PIN is
// required; when editing, an empty one keeps what's stored.
func normalizeSecret(f secretFields, creating bool) (secretFields, error) {
	out := secretFields{
		Title:    collapseSpaces(f.Title),
		Username: strings.TrimSpace(f.Username),
		// Passwords keep their spaces, only line breaks at the ends go.
		Secret: strings.Trim(f.Secret, "\r\n"),
		Notes:  strings.TrimSpace(f.Notes),
	}
	if out.Title == "" {
		return out, errors.New("Title is required")
	}
	if len([]rune(out.Title)) > maxSecretTitle {
		return out, fmt.Errorf("Title can be at most %d characters", maxSecretTitle)
	}
	if len([]rune(out.Username)) > maxSecretUsername {
		return out, fmt.Errorf("Username can be at most %d characters", maxSecretUsername)
	}
	if creating && out.Secret == "" {
		return out, errors.New("Enter the password or PIN")
	}
	if strings.ContainsAny(out.Secret, "\r\n") {
		return out, errors.New("Password or PIN must be on one line")
	}
	if len([]rune(out.Secret)) > maxSecretValue {
		return out, fmt.Errorf("Password or PIN can be at most %d characters", maxSecretValue)
	}
	if len([]rune(out.Notes)) > maxSecretNotes {
		return out, fmt.Errorf("Notes can be at most %d characters", maxSecretNotes)
	}
	return out, nil
}

const secretPrefix = "v1:"

func secretKey(jwtSecret []byte) []byte {
	sum := sha256.Sum256(append([]byte("crewtak-passwords:"), jwtSecret...))
	return sum[:]
}

func secretAEAD(jwtSecret []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(secretKey(jwtSecret))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealSecret encrypts a password / PIN for storage.
func sealSecret(jwtSecret []byte, plain string) (string, error) {
	aead, err := secretAEAD(jwtSecret)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plain), nil)
	return secretPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

var errSecretUnreadable = errors.New("This password can't be read (the server key changed). Edit the entry and type it in again.")

// openSecret decrypts a stored password / PIN.
func openSecret(jwtSecret []byte, stored string) (string, error) {
	if !strings.HasPrefix(stored, secretPrefix) {
		return "", errSecretUnreadable
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, secretPrefix))
	if err != nil {
		return "", errSecretUnreadable
	}
	aead, err := secretAEAD(jwtSecret)
	if err != nil {
		return "", err
	}
	if len(raw) < aead.NonceSize() {
		return "", errSecretUnreadable
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return "", errSecretUnreadable
	}
	return string(plain), nil
}
