package auth

import "testing"

func TestSign_BadSeed(t *testing.T) {
	// not valid base64
	if _, err := Sign("!!!not-base64!!!", 1, "GET", "/x", nil); err == nil {
		t.Error("bad base64 seed should error")
	}
	// valid base64 but wrong length (not 32 bytes)
	if _, err := Sign("QUJD", 1, "GET", "/x", nil); err == nil { // "ABC"
		t.Error("wrong-length seed should error")
	}
}

func TestVerify_BadInputs(t *testing.T) {
	kp, _ := GenerateKeypair()
	sig, _ := Sign(kp.PrivateKey, 1, "GET", "/x", nil)

	// bad key base64
	if Verify("!!!", sig, 1, "GET", "/x", nil) {
		t.Error("bad key base64 should fail")
	}
	// wrong-length key (valid base64, not 32 bytes)
	if Verify("QUJD", sig, 1, "GET", "/x", nil) {
		t.Error("wrong-length key should fail")
	}
	// bad signature base64
	if Verify(kp.PublicKey, "!!!", 1, "GET", "/x", nil) {
		t.Error("bad sig base64 should fail")
	}
	// valid encodings, wrong signature bytes
	if Verify(kp.PublicKey, kp.PublicKey, 1, "GET", "/x", nil) {
		t.Error("wrong signature should fail")
	}
}
