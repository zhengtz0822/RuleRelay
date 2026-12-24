package receiver

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"net/netip"
	"os"
	"rule-relay/internal/wire"
	"time"
)

func newPair(host string) ([]byte, []byte, error) {
	host, err := wire.NormalizeHost(host)
	if err != nil {
		return nil, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	template := &x509.Certificate{
		NotBefore:   now.Add(-5 * time.Minute),
		NotAfter:    now.AddDate(1, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		template.IPAddresses = []net.IP{addr.AsSlice()}
	} else {
		template.DNSNames = []string{host}
	}
	certificate, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	privateKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return certificate, privateKey, nil
}

func CreateCertificate(host, certPath, keyPath string) error {
	certificate, privateKey, err := newPair(host)
	if err != nil {
		return err
	}
	if err := writePEM(keyPath, "PRIVATE KEY", privateKey, 0600); err != nil {
		return err
	}
	if err := writePEM(certPath, "CERTIFICATE", certificate, 0644); err != nil {
		return errors.Join(err, os.Remove(keyPath))
	}
	return nil
}

func writePEM(path, label string, data []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	writeErr := pem.Encode(file, &pem.Block{Type: label, Bytes: data})
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	return nil
}
