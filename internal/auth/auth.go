// Package auth implements the two Nobitex authentication mechanisms and the
// key/token generation used by the internal admin endpoints.
//
// The Ed25519 scheme is byte-compatible with routexec's client
// (routexec/internal/domain/sources/nobitex_spot/client.go):
//
//	Nobitex-Key       = URL-base64(ed25519 public key)   -- opaque, echoed as-is
//	Nobitex-Timestamp = unix seconds
//	Nobitex-Signature = URL-base64(ed25519.Sign(priv, "<ts><METHOD><path><body>"))
//	secret_key        = URL-base64(32-byte seed)  -> ed25519.NewKeyFromSeed(seed)
package auth

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strconv"
)

// Keypair holds the two URL-base64 strings handed to a client: the public key
// (used as Nobitex-Key / routexec api_key) and the private seed (used as
// routexec secret_key).
type Keypair struct {
	PublicKey  string // URL-base64 of the 32-byte Ed25519 public key
	PrivateKey string // URL-base64 of the 32-byte Ed25519 seed
}

// GenerateKeypair creates a fresh Ed25519 keypair.
func GenerateKeypair() (Keypair, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return Keypair{}, err
	}
	return Keypair{
		PublicKey:  base64.URLEncoding.EncodeToString(pub),
		PrivateKey: base64.URLEncoding.EncodeToString(priv.Seed()),
	}, nil
}

// SignatureMessage builds the exact byte string signed/verified:
// "<unixSeconds><METHOD><path><body>".
func SignatureMessage(ts int64, method, path string, body []byte) []byte {
	msg := make([]byte, 0, len(method)+len(path)+len(body)+12)
	msg = strconv.AppendInt(msg, ts, 10)
	msg = append(msg, method...)
	msg = append(msg, path...)
	msg = append(msg, body...)
	return msg
}

// Sign produces the URL-base64 signature for a request, given the URL-base64
// seed (routexec's secret_key). Used by tests and the signed-request e2e helper.
func Sign(seedB64 string, ts int64, method, path string, body []byte) (string, error) {
	seed, err := base64.URLEncoding.DecodeString(seedB64)
	if err != nil {
		return "", fmt.Errorf("decode seed: %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return "", fmt.Errorf("bad seed length %d", len(seed))
	}
	priv := ed25519.NewKeyFromSeed(seed)
	sig := ed25519.Sign(priv, SignatureMessage(ts, method, path, body))
	return base64.URLEncoding.EncodeToString(sig), nil
}

// Verify checks a Nobitex signature. nobitexKey is the URL-base64 public key
// (the Nobitex-Key header), signature is the URL-base64 signature.
func Verify(nobitexKey, signature string, ts int64, method, path string, body []byte) bool {
	pub, err := base64.URLEncoding.DecodeString(nobitexKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	sig, err := base64.URLEncoding.DecodeString(signature)
	if err != nil {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(pub), SignatureMessage(ts, method, path, body), sig)
}

// GenerateToken returns a 40-char hex bearer token (Nobitex-style).
func GenerateToken() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NewUID returns a random RFC-4122 v4 UUID string (used for User.UID).
func NewUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
