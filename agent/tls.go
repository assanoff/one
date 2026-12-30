// Copyright 2026 Rustam Assanov. All rights reserved.
// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

package agent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/fileflow"
)

// MakeCert writes a self-signed certificate for the agent and its key into
// certFile and keyFile, for the host names and addresses given plus this
// machine's name and localhost. Clients do not trust it by a CA: they keep
// its fingerprint (one agent trust) and compare it at every connection.
func MakeCert(certFile, keyFile string, hosts []string) (fingerprint string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return "", err
	}
	name, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "one agent " + name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range append([]string{name, "localhost", "127.0.0.1", "::1"}, hosts...) {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if h != "" {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(certFile), 0o700); err != nil {
		return "", err
	}
	if err := fileflow.ReplaceBytes(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return "", err
	}
	if err := fileflow.ReplaceBytes(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return "", err
	}
	return Fingerprint(der), nil
}

// Fingerprint is the SHA-256 of a certificate, as hex pairs: AB:CD and so on.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

// SameFingerprint compares fingerprints written with or without colons and
// the sha256: prefix, in any case.
func SameFingerprint(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToUpper(strings.TrimSpace(s))
		s = strings.TrimPrefix(s, "SHA256:")
		return strings.NewReplacer(":", "", " ", "").Replace(s)
	}
	return a != "" && norm(a) == norm(b)
}

// CertFingerprint reads a certificate file's fingerprint.
func CertFingerprint(certFile string) (string, error) {
	der, err := certDER(certFile)
	if err != nil {
		return "", err
	}
	return Fingerprint(der), nil
}

// CertExpires is the time the agent's certificate is good until; an error
// when it, or the key that goes with it, is not to be used.
func CertExpires(certFile, keyFile string) (time.Time, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return time.Time{}, err
	}
	return cert.Leaf.NotAfter, nil
}

// certDER is the certificate of a PEM file.
func certDER(certFile string) ([]byte, error) {
	data, err := os.ReadFile(certFile)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%s: не сертификат PEM", certFile)
	}
	return block.Bytes, nil
}

// ErrCertificate is an agent that shows another certificate than the one
// trusted: asking it again will not help.
var ErrCertificate = errors.New("сертификат агента не тот")

// PinnedTLS is a client TLS configuration that trusts exactly the
// certificate with this fingerprint, whatever its names: the agent's
// certificate is self-signed.
func PinnedTLS(fingerprint string) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // verified below by the pinned fingerprint
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("агент не показал сертификат")
			}
			got := Fingerprint(cs.PeerCertificates[0].Raw)
			if !SameFingerprint(got, fingerprint) {
				return fmt.Errorf("%w: отпечаток %s, а записан %s; "+
					"если агент переустановлен, сверьте отпечаток с one agent status на сервере "+
					"и повторите one agent trust", ErrCertificate, got, fingerprint)
			}
			return nil
		},
	}
}
