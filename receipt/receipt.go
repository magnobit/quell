// Copyright 2026 Magnobit, Inc. All rights reserved.

// Package receipt signs and verifies quell-signed-receipt-v1: an Ed25519
// signature over the digest of an assurance artifact together with the
// scoped claim that artifact establishes (what kind of check, its outcome,
// method, tolerance, coverage, engine identity, and what it does not claim).
//
// A receipt proves who signed which claim about which bytes. Verification
// re-derives the claim from the artifact, so a receipt cannot state more than
// the artifact does. It does not attest hardware execution or fidelity, and
// it does not re-run the check: replay (quell qec certificate-replay, quell
// assurance replay) does that.
package receipt

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/qec"
)

const Schema = "quell-signed-receipt-v1"

// Artifact kinds a receipt can cover.
const (
	KindExperimentLock = "quell-experiment-lock"
	KindVerification   = "quell-ir-verification"
	KindQECCertificate = "quell-qec-certificate"
)

// Claim is the scoped statement a receipt signs. Every field is derived from
// the artifact; none is free text from the signer.
type Claim struct {
	Kind         string   `json:"kind"`
	ArtifactID   string   `json:"artifact_id,omitempty"` // the artifact's own checksum, when it has one
	Outcome      string   `json:"outcome"`
	Method       string   `json:"method"`
	Tolerance    float64  `json:"tolerance,omitempty"`
	MaximumError float64  `json:"maximum_error,omitempty"`
	Coverage     string   `json:"coverage,omitempty"` // e.g. "basis_inputs=16", "n=20000"
	Bound        float64  `json:"bound,omitempty"`
	Engine       string   `json:"engine,omitempty"`       // backend or method family
	BinaryHash   string   `json:"binary_hash,omitempty"`  // Quell executable that produced it
	Dependencies string   `json:"dependencies,omitempty"` // digest of the dependency list
	Assumptions  []string `json:"assumptions,omitempty"`
	NotClaimed   []string `json:"not_claimed"`
}

// Receipt is the signed artifact.
type Receipt struct {
	Schema         string `json:"schema"`
	Claim          Claim  `json:"claim"`
	ArtifactDigest string `json:"artifact_digest"` // sha256 of the artifact's canonical JSON
	KeyID          string `json:"key_id"`
	PublicKey      string `json:"public_key"` // base64 Ed25519
	IssuedAt       string `json:"issued_at"`  // RFC 3339, UTC
	Signature      string `json:"signature"`  // base64 Ed25519 over the canonical receipt without this field
}

var alwaysNotClaimed = []string{"hardware execution or physical fidelity", "authenticity of the inputs before they were locked", "that the check was re-run at verification time"}

// ClaimFor derives the claim an artifact supports.
func ClaimFor(kind string, artifact any) (Claim, error) {
	c := Claim{Kind: kind, NotClaimed: append([]string(nil), alwaysNotClaimed...)}
	switch kind {
	case KindExperimentLock:
		e, ok := artifact.(*assurance.Experiment)
		if !ok || e == nil {
			return c, errors.New("receipt: experiment-lock needs *assurance.Experiment")
		}
		v := e.Verification
		c.ArtifactID, c.Outcome, c.Method = e.Checksum, string(v.Status), v.Method
		c.Tolerance, c.MaximumError = v.Tolerance, v.MaximumError
		c.Coverage = fmt.Sprintf("basis_inputs=%d", v.BasisInputs)
		c.Engine = v.Backend
		if v.BackendVersion != "" {
			c.Engine += "@" + v.BackendVersion
		}
		c.BinaryHash = e.BinaryHash
		c.Dependencies = digestOf(e.Dependencies)
		c.Assumptions = append(append([]string(nil), v.Assumptions...), "noise: "+e.NoiseAssumption, "replay contract: "+e.ReplayContract)
	case KindVerification:
		v, ok := artifact.(*assurance.Verification)
		if !ok || v == nil {
			return c, errors.New("receipt: ir-verification needs *assurance.Verification")
		}
		c.Outcome, c.Method, c.Tolerance, c.MaximumError = string(v.Status), v.Method, v.Tolerance, v.MaximumError
		c.Coverage = fmt.Sprintf("basis_inputs=%d", v.BasisInputs)
		c.Engine = v.Backend
		c.Assumptions = append([]string(nil), v.Assumptions...)
	case KindQECCertificate:
		q, ok := artifact.(*qec.Certificate)
		if !ok || q == nil {
			return c, errors.New("receipt: qec-certificate needs *qec.Certificate")
		}
		c.ArtifactID, c.Outcome, c.Method, c.Bound = q.Checksum, q.Status, q.Method, q.Bound
		if q.Decision != "" {
			c.Outcome += "/" + q.Decision
		}
		c.Coverage = fmt.Sprintf("claim=%s n=%d delta=%g record=%s", q.Claim, q.N, q.Delta, q.RecordHash)
		c.Assumptions = append([]string(nil), q.Assumptions...)
		c.NotClaimed = append(c.NotClaimed, q.NotClaimed...)
	default:
		return c, fmt.Errorf("receipt: unknown artifact kind %q", kind)
	}
	return c, nil
}

// KeyID is the first 16 bytes of SHA-256 of the public key, in hex.
func KeyID(pub ed25519.PublicKey) string {
	s := sha256.Sum256(pub)
	return hex.EncodeToString(s[:16])
}

// Sign issues a receipt for an artifact of the given kind.
func Sign(priv ed25519.PrivateKey, kind string, artifact any, issuedAt time.Time) (*Receipt, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, errors.New("receipt: invalid Ed25519 private key")
	}
	claim, err := ClaimFor(kind, artifact)
	if err != nil {
		return nil, err
	}
	pub := priv.Public().(ed25519.PublicKey)
	r := &Receipt{Schema: Schema, Claim: claim, ArtifactDigest: digestOf(artifact), KeyID: KeyID(pub),
		PublicKey: base64.StdEncoding.EncodeToString(pub), IssuedAt: issuedAt.UTC().Format(time.RFC3339)}
	msg, err := r.message()
	if err != nil {
		return nil, err
	}
	r.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
	return r, nil
}

// Verify checks a receipt against the artifact it covers and a set of
// trusted public keys. It fails if the signature, the key, the artifact
// digest, or the claim (re-derived from the artifact) does not match.
func Verify(r *Receipt, artifact any, trusted []ed25519.PublicKey) error {
	if r == nil || r.Schema != Schema {
		return errors.New("receipt: not a " + Schema)
	}
	pubBytes, err := base64.StdEncoding.DecodeString(r.PublicKey)
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		return errors.New("receipt: invalid public key")
	}
	pub := ed25519.PublicKey(pubBytes)
	if KeyID(pub) != r.KeyID {
		return errors.New("receipt: key_id does not match the public key")
	}
	isTrusted := false
	for _, t := range trusted {
		isTrusted = isTrusted || pub.Equal(t)
	}
	if !isTrusted {
		return errors.New("receipt: signed by a key that is not trusted")
	}
	sig, err := base64.StdEncoding.DecodeString(r.Signature)
	if err != nil {
		return errors.New("receipt: invalid signature encoding")
	}
	msg, err := r.message()
	if err != nil {
		return err
	}
	if !ed25519.Verify(pub, msg, sig) {
		return errors.New("receipt: signature does not verify")
	}
	if digestOf(artifact) != r.ArtifactDigest {
		return errors.New("receipt: artifact does not match the signed digest")
	}
	want, err := ClaimFor(r.Claim.Kind, artifact)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(want, r.Claim) {
		return errors.New("receipt: signed claim differs from what the artifact establishes")
	}
	return nil
}

// CanonicalMessage returns the exact bytes a receipt's signature covers.
func CanonicalMessage(r *Receipt) ([]byte, error) { return r.message() }

// EncodeSignature formats a raw Ed25519 signature as stored in a receipt.
func EncodeSignature(sig []byte) string { return base64.StdEncoding.EncodeToString(sig) }

// message is the canonical byte string that is signed: the receipt's JSON
// with the signature field empty.
func (r *Receipt) message() ([]byte, error) {
	c := *r
	c.Signature = ""
	b, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return append([]byte("quell-signed-receipt-v1\n"), b...), nil
}

func digestOf(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "unencodable"
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(b))
}
