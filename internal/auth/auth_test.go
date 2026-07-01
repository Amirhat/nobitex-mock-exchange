package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestSignVerifyRoundTrip(t *testing.T) {
	kp, err := GenerateKeypair()
	if err != nil {
		t.Fatal(err)
	}
	ts := int64(1705320600)
	method, path, body := "POST", "/market/orders/add", []byte(`{"type":"buy"}`)

	sig, err := Sign(kp.PrivateKey, ts, method, path, body)
	if err != nil {
		t.Fatal(err)
	}
	if !Verify(kp.PublicKey, sig, ts, method, path, body) {
		t.Fatal("valid signature failed to verify")
	}
	// Tampered timestamp must fail.
	if Verify(kp.PublicKey, sig, ts+1, method, path, body) {
		t.Fatal("verification passed for tampered timestamp")
	}
	// Tampered body must fail.
	if Verify(kp.PublicKey, sig, ts, method, path, []byte(`{"type":"sell"}`)) {
		t.Fatal("verification passed for tampered body")
	}
}

// TestRoutexecInterop asserts the exact construction routexec uses:
// secret_key = URL-base64(seed) -> ed25519.NewKeyFromSeed; signature over
// "<ts><METHOD><path><body>"; header = URL-base64(sig). We reproduce routexec's
// side manually and verify our Verify accepts it.
func TestRoutexecInterop(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	seedB64 := base64.URLEncoding.EncodeToString(priv.Seed())
	keyB64 := base64.URLEncoding.EncodeToString(pub)

	ts := int64(1782914900)
	method, path, body := "GET", "/users/wallets/list", []byte("")

	// routexec's exact side:
	msg := SignatureMessage(ts, method, path, body)
	rxPriv := ed25519.NewKeyFromSeed(mustDecode(t, seedB64))
	rxSig := base64.URLEncoding.EncodeToString(ed25519.Sign(rxPriv, msg))

	if !Verify(keyB64, rxSig, ts, method, path, body) {
		t.Fatal("mock failed to verify a routexec-constructed signature")
	}
	// And our own Sign must produce the same signature.
	oursSig, _ := Sign(seedB64, ts, method, path, body)
	if oursSig != rxSig {
		t.Fatalf("Sign mismatch: ours=%s routexec=%s", oursSig, rxSig)
	}
}

func TestGenerateTokenAndUID(t *testing.T) {
	tok, err := GenerateToken()
	if err != nil || len(tok) != 40 {
		t.Fatalf("token = %q (len %d), err %v", tok, len(tok), err)
	}
	uid, err := NewUID()
	if err != nil || len(uid) != 36 {
		t.Fatalf("uid = %q (len %d), err %v", uid, len(uid), err)
	}
}

func mustDecode(t *testing.T, s string) []byte {
	b, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
