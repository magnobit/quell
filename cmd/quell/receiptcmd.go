// Copyright 2026 Magnobit, Inc. All rights reserved.

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/magnobit/quell/assurance"
	"github.com/magnobit/quell/qec"
	"github.com/magnobit/quell/receipt"
	"github.com/spf13/cobra"
)

// newReceiptCmd: quell assure receipt keygen|sign|verify.
func newReceiptCmd() *cobra.Command {
	root := &cobra.Command{Use: "receipt", Short: "Sign and verify quell-signed-receipt-v1 receipts for assurance artifacts"}
	root.AddCommand(&cobra.Command{Use: "keygen <dir>", Short: "Write an Ed25519 key pair (receipt.key, mode 0600; receipt.pub)", Args: cobra.ExactArgs(1), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				return err
			}
			keyPath, pubPath := filepath.Join(args[0], "receipt.key"), filepath.Join(args[0], "receipt.pub")
			if _, err := os.Stat(keyPath); err == nil {
				return fmt.Errorf("%s already exists; not overwriting", keyPath)
			}
			if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(priv.Seed())+"\n"), 0600); err != nil {
				return err
			}
			if err := os.WriteFile(pubPath, []byte(base64.StdEncoding.EncodeToString(pub)+"\n"), 0644); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "key_id %s\npublic key %s\n", receipt.KeyID(pub), pubPath)
			return nil
		}})
	root.AddCommand(&cobra.Command{Use: "sign <receipt.key> <experiment-lock|ir-verification|qec-certificate> <artifact.json>", Short: "Sign the claim an artifact establishes", Args: cobra.ExactArgs(3), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			seed, err := readKeyFile(args[0], ed25519.SeedSize)
			if err != nil {
				return err
			}
			kind, artifact, err := loadArtifact(args[1], args[2])
			if err != nil {
				return err
			}
			r, err := receipt.Sign(ed25519.NewKeyFromSeed(seed), kind, artifact, time.Now())
			if err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(r)
		}})
	root.AddCommand(&cobra.Command{Use: "verify <receipt.pub>[,<more.pub>] <receipt.json> <artifact.json>", Short: "Verify a receipt against its artifact and trusted keys", Args: cobra.ExactArgs(3), SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			var trusted []ed25519.PublicKey
			for _, p := range strings.Split(args[0], ",") {
				k, err := readKeyFile(p, ed25519.PublicKeySize)
				if err != nil {
					return err
				}
				trusted = append(trusted, ed25519.PublicKey(k))
			}
			raw, err := readLimitedFile(args[1], 4<<20)
			if err != nil {
				return err
			}
			var r receipt.Receipt
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			_, artifact, err := loadArtifact(strings.TrimPrefix(r.Claim.Kind, "quell-"), args[2])
			if err != nil {
				return err
			}
			if err := receipt.Verify(&r, artifact, trusted); err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"schema": "quell-receipt-verification-v1", "status": "VERIFIED", "key_id": r.KeyID, "claim": r.Claim})
		}})
	return root
}

func readKeyFile(path string, size int) ([]byte, error) {
	raw, err := readLimitedFile(path, 4096)
	if err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(b) != size {
		return nil, fmt.Errorf("%s is not a valid key file", path)
	}
	return b, nil
}

func loadArtifact(kind, path string) (string, any, error) {
	raw, err := readLimitedFile(path, 64<<20)
	if err != nil {
		return "", nil, err
	}
	switch kind {
	case "experiment-lock":
		var e assurance.Experiment
		return receipt.KindExperimentLock, &e, json.Unmarshal(raw, &e)
	case "ir-verification":
		var v assurance.Verification
		return receipt.KindVerification, &v, json.Unmarshal(raw, &v)
	case "qec-certificate":
		var c qec.Certificate
		return receipt.KindQECCertificate, &c, json.Unmarshal(raw, &c)
	}
	return "", nil, fmt.Errorf("unknown artifact kind %q", kind)
}
