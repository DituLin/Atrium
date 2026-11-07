package agentruntime

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestProjectTLSFixedPrivateIdentity(t *testing.T) {
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	cfg, err := EnsureProjectTLS(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MinVersion != tls.VersionTLS13 || len(cfg.Certificates) != 1 {
		t.Fatal("invalid TLS configuration")
	}
	leaf, err := x509.ParseCertificate(cfg.Certificates[0].Certificate[0])
	if err != nil || leaf.VerifyHostname("127.0.0.1") != nil {
		t.Fatal("missing loopback identity")
	}
	if err = leaf.CheckSignature(leaf.SignatureAlgorithm, leaf.RawTBSCertificate, leaf.Signature); err != nil {
		t.Fatal("invalid self-signed identity", err)
	}
	certPath := filepath.Join(dir, "project-tls", "server-cert.pem")
	first, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureProjectTLS(dir)
	if err != nil || !bytes.Equal(cfg.Certificates[0].Certificate[0], second.Certificates[0].Certificate[0]) {
		t.Fatal("identity rotated on restart", err)
	}
	for _, name := range []string{"server-cert.pem", "server-key.pem"} {
		info, err := os.Lstat(filepath.Join(dir, "project-tls", name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal("material not private", err)
		}
	}
	block, _ := pem.Decode(first)
	if block == nil || !bytes.Equal(block.Bytes, leaf.Raw) {
		t.Fatal("certificate fingerprint bytes differ")
	}
}
func TestProjectTLSRejectsUnsafeOrIncompleteMaterial(t *testing.T) {
	for _, kind := range []string{"public-directory", "public-key", "certificate-symlink", "missing-key", "invalid-certificate", "expired"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			os.Chmod(dir, 0700)
			now := time.Now()
			if kind == "expired" {
				now = now.Add(-100 * 24 * time.Hour)
			}
			if _, err := ensureProjectTLSAt(dir, now); err != nil {
				t.Fatal(err)
			}
			root := filepath.Join(dir, "project-tls")
			cert := filepath.Join(root, "server-cert.pem")
			key := filepath.Join(root, "server-key.pem")
			switch kind {
			case "public-directory":
				os.Chmod(root, 0755)
			case "public-key":
				os.Chmod(key, 0644)
			case "certificate-symlink":
				os.Rename(cert, cert+".original")
				os.Symlink(cert+".original", cert)
			case "missing-key":
				os.Remove(key)
			case "invalid-certificate":
				os.WriteFile(cert, []byte("invalid"), 0600)
			}
			if _, err := EnsureProjectTLS(dir); err == nil {
				t.Fatal("unsafe TLS identity accepted")
			}
		})
	}
}
