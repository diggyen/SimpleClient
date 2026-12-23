package manage

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/diggyen/SimpleClient/internal/version"
)

// The panel's certificate is the kiosk's own making: it has no name anyone
// could vouch for. It is kept, so that a browser that has accepted it once
// notices another.
var (
	certRun  = "/run/sc-panel.pem"
	certData = "/data/simpleclient/panel.pem"
	certEFI  = "simpleclient/panel.pem"
)

func certificate(installed bool) (tls.Certificate, error) {
	if b, err := os.ReadFile(certRun); err == nil {
		if c, err := tls.X509KeyPair(b, b); err == nil {
			return c, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return tls.Certificate{}, err
	}
	// A kiosk's clock can be years behind; see update's tlsTime.
	from := time.Now()
	if b := version.Built(); from.Before(b) {
		from = b
	}
	t := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "SimpleClient"},
		DNSNames:              []string{"simpleclient"},
		NotBefore:             from.AddDate(-1, 0, 0),
		NotAfter:              from.AddDate(20, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, key.Public(), key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return tls.Certificate{}, err
	}
	b := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd})...)
	if err := writeFile(certRun, b); err != nil {
		return tls.Certificate{}, err
	}
	// Not kept, the next boot makes another.
	_ = keep(installed, func(p string) error { return writeFile(p, b) }, certData, certEFI)
	return tls.X509KeyPair(b, b)
}

// fingerprint is the certificate's SHA-256, as browsers show it.
func fingerprint(c tls.Certificate) string {
	sum := sha256.Sum256(c.Certificate[0])
	var s []string
	for _, b := range sum {
		s = append(s, fmt.Sprintf("%02X", b))
	}
	return strings.Join(s, ":")
}
