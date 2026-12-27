package server

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

const (
	certName = "ingest-cert.pem"
	keyName  = "ingest-key.pem"
	// Agents recognise this certificate by its fingerprint, so its end date protects nothing.
	certYears = 20
	fileMode  = 0o600
	dirMode   = 0o700
)

// ownCertificate returns the certificate in dir and creates it on the first call. The key is written
// last, so a certificate without a key means that an earlier attempt was interrupted.
func ownCertificate(dir string) (tls.Certificate, error) {
	certPath, keyPath := filepath.Join(dir, certName), filepath.Join(dir, keyName)
	if _, err := os.Stat(keyPath); errors.Is(err, fs.ErrNotExist) {
		if err := createCertificate(certPath, keyPath); err != nil {
			return tls.Certificate{}, fmt.Errorf("create certificate: %w", err)
		}
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("load certificate: %w", err)
	}
	return cert, nil
}

func createCertificate(certPath, keyPath string) error {
	if err := os.MkdirAll(filepath.Dir(certPath), dirMode); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "gozcutelemetri"},
		DNSNames:     []string{"gozcutelemetri"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(certYears, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := writePEM(certPath, "CERTIFICATE", cert); err != nil {
		return err
	}
	return writePEM(keyPath, "PRIVATE KEY", private)
}

func writePEM(path, kind string, content []byte) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: content}), fileMode); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
