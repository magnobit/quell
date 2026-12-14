package receipt_test

import (
	"context"
	"crypto/ed25519"
	"strings"
	"testing"
	"time"

	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/qec"
	"github.com/magnobit/quell/receipt"
)

func keyPair(t *testing.T, seed byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	s := make([]byte, ed25519.SeedSize)
	for i := range s {
		s[i] = seed + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(s)
	return priv.Public().(ed25519.PublicKey), priv
}

func certificate(t *testing.T) *qec.Certificate {
	out := make([]bool, 5000)
	for i := 0; i < 5000; i += 900 {
		out[i] = true
	}
	rec, err := qec.NewShotRecord(out, "imported")
	if err != nil {
		t.Fatal(err)
	}
	c, err := qec.Certify(rec, qec.CertificateRequest{Claim: qec.ClaimThreshold, Target: 5e-3})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestReceiptSignVerifyAndTamper(t *testing.T) {
	pub, priv := keyPair(t, 1)
	other, otherPriv := keyPair(t, 9)
	at := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	c := certificate(t)
	r, err := receipt.Sign(priv, receipt.KindQECCertificate, c, at)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(r.Claim.Outcome, "CERTIFIED/") || r.Claim.Bound != c.Bound {
		t.Fatalf("claim not derived from the certificate: %+v", r.Claim)
	}
	if err := receipt.Verify(r, c, []ed25519.PublicKey{other, pub}); err != nil {
		t.Fatalf("valid receipt rejected: %v", err)
	}
	// Untrusted signer.
	if err := receipt.Verify(r, c, []ed25519.PublicKey{other}); err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("untrusted key accepted: %v", err)
	}
	// Edited artifact.
	edited := *c
	edited.Bound = c.Bound / 2
	if err := receipt.Verify(r, &edited, []ed25519.PublicKey{pub}); err == nil || !strings.Contains(err.Error(), "digest") {
		t.Fatalf("edited artifact accepted: %v", err)
	}
	// Edited receipt claim breaks the signature.
	bad := *r
	bad.Claim.Outcome = "CERTIFIED/BELOW-EVERYTHING"
	if err := receipt.Verify(&bad, c, []ed25519.PublicKey{pub}); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("edited claim accepted: %v", err)
	}
	// A signer who signs a claim the artifact does not support is caught,
	// even with a valid signature from a trusted key.
	lie := *r
	lie.Claim.NotClaimed = nil
	lie.Signature = ""
	resigned, _ := receipt.Sign(otherPriv, receipt.KindQECCertificate, c, at)
	lie.PublicKey, lie.KeyID = resigned.PublicKey, resigned.KeyID
	forged := signRaw(t, otherPriv, &lie)
	if err := receipt.Verify(forged, c, []ed25519.PublicKey{other}); err == nil || !strings.Contains(err.Error(), "claim differs") {
		t.Fatalf("overstated claim accepted: %v", err)
	}
}

// signRaw signs an arbitrary receipt body, as a dishonest signer could.
func signRaw(t *testing.T, priv ed25519.PrivateKey, r *receipt.Receipt) *receipt.Receipt {
	c := *r
	c.Signature = ""
	b, err := receipt.CanonicalMessage(&c)
	if err != nil {
		t.Fatal(err)
	}
	c.Signature = receipt.EncodeSignature(ed25519.Sign(priv, b))
	return &c
}

func TestReceiptForIRVerification(t *testing.T) {
	pub, priv := keyPair(t, 3)
	v, err := assurance.VerifyIR(context.Background(), "H 0\nH 0\nX 1\n", "X 1\n", nil, 1e-9)
	if err != nil {
		t.Fatal(err)
	}
	r, err := receipt.Sign(priv, receipt.KindVerification, &v, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if r.Claim.Outcome != string(v.Status) || r.Claim.Coverage == "" {
		t.Fatalf("claim: %+v", r.Claim)
	}
	if err := receipt.Verify(r, &v, []ed25519.PublicKey{pub}); err != nil {
		t.Fatal(err)
	}
	v.Status = assurance.Failed
	if err := receipt.Verify(r, &v, []ed25519.PublicKey{pub}); err == nil {
		t.Fatal("receipt still verifies after the verification outcome changed")
	}
}
