package agentruntime

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// EnsureProjectTLS creates a dedicated pinned local identity once. Incomplete,
// expired or changed material requires explicit repair and fresh native pairing;
// the service never silently rotates the identity or installs a trust anchor.
func EnsureProjectTLS(dataDir string) (*tls.Config, error) {
	return ensureProjectTLSAt(dataDir, time.Now())
}
func ensureProjectTLSAt(dataDir string, now time.Time) (*tls.Config, error) {
	invalid := errors.New("project_tls_identity_invalid")
	parent, err := os.Lstat(dataDir)
	if err != nil || !parent.IsDir() || parent.Mode().Perm() != 0700 {
		return nil, invalid
	}
	dir := filepath.Join(dataDir, "project-tls")
	err = os.Mkdir(dir, 0700)
	if err == nil {
		key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if e != nil {
			return nil, invalid
		}
		serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
		if e != nil {
			return nil, invalid
		}
		template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "Atrium Project Companion Local Service"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(90 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
		cert, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
		if e != nil {
			return nil, invalid
		}
		keyBytes, e := x509.MarshalPKCS8PrivateKey(key)
		if e != nil {
			return nil, invalid
		}
		if e = atomicPrivateFile(filepath.Join(dir, "server-key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes})); e != nil {
			return nil, invalid
		}
		if e = atomicPrivateFile(filepath.Join(dir, "server-cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})); e != nil {
			return nil, invalid
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, invalid
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return nil, invalid
	}
	read := func(name string) ([]byte, error) {
		path := filepath.Join(dir, name)
		before, e := os.Lstat(path)
		if e != nil || !before.Mode().IsRegular() || before.Mode().Perm() != 0600 || before.Size() > 8192 {
			return nil, invalid
		}
		f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if e != nil {
			return nil, invalid
		}
		defer f.Close()
		opened, e := f.Stat()
		if e != nil || !os.SameFile(before, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm() != 0600 {
			return nil, invalid
		}
		raw, e := io.ReadAll(io.LimitReader(f, 8193))
		if e != nil || len(raw) > 8192 {
			return nil, invalid
		}
		return raw, nil
	}
	certBytes, err := read("server-cert.pem")
	if err != nil {
		return nil, invalid
	}
	keyBytes, err := read("server-key.pem")
	if err != nil {
		return nil, invalid
	}
	cert, err := tls.X509KeyPair(certBytes, keyBytes)
	if err != nil || len(cert.Certificate) != 1 {
		return nil, invalid
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil || leaf.IsCA || !now.After(leaf.NotBefore) || !now.Before(leaf.NotAfter) || leaf.VerifyHostname("127.0.0.1") != nil || leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature) != nil {
		return nil, invalid
	}
	if len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		return nil, invalid
	}
	cert.Leaf = leaf
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}, nil
}
