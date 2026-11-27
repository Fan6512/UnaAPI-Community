package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Fan6512/UnaAPI-Community/services/business-api/internal/prelaunchreset"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "offline grant signing failed:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("prelaunch-authorization-sign", flag.ContinueOnError)
	var input, keyPath, output string
	fs.StringVar(&input, "input", "", "reviewed unsigned grant JSON")
	fs.StringVar(&keyPath, "private-key-file", "", "offline Ed25519 PKCS#8 PEM key file")
	fs.StringVar(&output, "output", "", "new signed grant JSON path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if input == "" || keyPath == "" || output == "" {
		return errors.New("--input, --private-key-file and --output are required")
	}
	raw, err := os.ReadFile(input)
	if err != nil || len(raw) > 8192 {
		return errors.New("read bounded unsigned grant")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var grant prelaunchreset.GrantPayload
	if err := decoder.Decode(&grant); err != nil || decoder.Decode(new(any)) != io.EOF {
		return errors.New("decode unsigned grant")
	}
	if err := prelaunchreset.ValidateGrantBinding(grant); err != nil {
		return err
	}
	if grant.GrantID != "" || !grant.IssuedAt.IsZero() || !grant.ExpiresAt.IsZero() {
		return errors.New("unsigned grant must omit ID and time window; signer generates them")
	}
	keyInfo, err := os.Stat(keyPath)
	if err != nil || keyInfo.Mode().Perm()&0077 != 0 {
		return errors.New("private key file missing or permissions too broad")
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return errors.New("read private key file")
	}
	block, rest := pem.Decode(keyPEM)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return errors.New("decode private key PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return errors.New("parse PKCS#8 private key")
	}
	privateKey, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return errors.New("private key is not Ed25519")
	}
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return errors.New("generate grant ID")
	}
	grant.GrantID = hex.EncodeToString(nonce)
	grant.IssuedAt = time.Now().UTC().Truncate(time.Second)
	grant.ExpiresAt = grant.IssuedAt.Add(15 * time.Minute)
	message, _ := json.Marshal(grant)
	signed, _ := json.MarshalIndent(prelaunchreset.SignedGrant{Grant: grant, Signature: hex.EncodeToString(ed25519.Sign(privateKey, message))}, "", "  ")
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("signed grant output must be a new file")
	}
	defer file.Close()
	if _, err := file.Write(append(signed, '\n')); err != nil {
		return errors.New("write signed grant")
	}
	if err := file.Sync(); err != nil {
		return errors.New("sync signed grant")
	}
	fmt.Fprintln(os.Stdout, "signed grant written")
	return nil
}
