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
	"io/fs"
	"math/big"
	"net"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/assanoff/one/config"
)

// MakeCert makes a self-signed certificate for the agent and its key, both in
// PEM, for the host names and addresses given plus this machine's name and
// localhost. Clients do not trust it by a CA: they keep its fingerprint (one
// agent connect) and compare it at every connection.
func MakeCert(hosts []string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return nil, nil, err
	}
	name, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: certOf + name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	hosts = append(ownHosts(name), hosts...)
	for i, h := range hosts {
		if h == "" || slices.Contains(hosts[:i], h) {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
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

// ReadCert is the certificate of a PEM file.
func ReadCert(certFile string) (*x509.Certificate, error) {
	der, err := certDER(certFile)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// certOf begins the name in a certificate; the machine it was made on follows.
const certOf = "one agent "

// ownHosts are what every certificate is for: the machine it was made on.
func ownHosts(name string) []string {
	return []string{name, "localhost", "127.0.0.1", "::1"}
}

// CertHosts are the names and then the addresses given to init --host for the
// certificate; none when there is no certificate. The name of the machine it
// was made on is not among them: the folder may have moved to another.
func CertHosts(certFile string) []string {
	cert, err := ReadCert(certFile)
	if err != nil {
		return nil
	}
	hosts := cert.DNSNames
	for _, ip := range cert.IPAddresses {
		hosts = append(hosts, ip.String())
	}
	own := ownHosts(strings.TrimPrefix(cert.Subject.CommonName, certOf))
	return slices.DeleteFunc(hosts, func(h string) bool {
		return slices.Contains(own, h)
	})
}

// Certificate is the agent's certificate with its key: of KeyFile, or a
// secret once they are encrypted.
func (c *Config) Certificate() (tls.Certificate, error) {
	cert, err := os.ReadFile(c.Path(CertFile))
	if err != nil {
		return tls.Certificate{}, err
	}
	key, err := os.ReadFile(c.Path(KeyFile))
	if errors.Is(err, fs.ErrNotExist) {
		secret, serr := c.Secrets.Get(TLSSecret)
		if !errors.Is(serr, config.ErrNotFound) {
			key, err = []byte(secret), serr
		}
	}
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(cert, key)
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
					"и повторите one agent connect", ErrCertificate, got, fingerprint)
			}
			return nil
		},
	}
}
