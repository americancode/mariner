package tlsconfig

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRootCAsIgnoresKubernetesProjectionMetadata(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "..data"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tls.key"), []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", dir)

	if _, err := RootCAs(); err != nil {
		t.Fatalf("RootCAs() returned an error for projected metadata: %v", err)
	}
}

func TestRootCAsLoadsMultipleProjectedSources(t *testing.T) {
	// Use distinct CAs and signed server certificates to verify actual trust,
	// rather than just checking that reading the mounted files succeeds.
	firstPEM, firstLeaf := testCAAndLeaf(t, "first")
	secondPEM, secondLeaf := testCAAndLeaf(t, "second")
	thirdPEM, thirdLeaf := testCAAndLeaf(t, "third")
	fourthPEM, fourthLeaf := testCAAndLeaf(t, "fourth")
	unselectedPEM, unselectedLeaf := testCAAndLeaf(t, "unselected")

	secretDir := projectCAFiles(t, map[string][]byte{
		"ca.crt":     firstPEM,
		"bundle.pem": []byte(string(secondPEM) + string(thirdPEM)),
		"tls.key":    []byte("not a certificate"),
	})
	configMapDir := projectCAFiles(t, map[string][]byte{
		// The same filename in a different source must not hide either CA.
		"ca.crt": fourthPEM,
	})
	// Kubernetes implements key selection by projecting only selected files.
	// A certificate outside the mounted source directories must remain untrusted.
	if err := os.WriteFile(filepath.Join(t.TempDir(), "unselected.crt"), unselectedPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("SSL_CERT_DIR", strings.Join([]string{secretDir, configMapDir}, string(os.PathListSeparator)))

	pool, err := RootCAs()
	if err != nil {
		t.Fatalf("RootCAs() returned an error: %v", err)
	}
	for name, leaf := range map[string]*x509.Certificate{
		"first source, first file":                firstLeaf,
		"first source, bundle first certificate":  secondLeaf,
		"first source, bundle second certificate": thirdLeaf,
		"second source, matching filename":        fourthLeaf,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ca-test.example"}); err != nil {
				t.Fatalf("server certificate signed by mounted CA was not trusted: %v", err)
			}
		})
	}
	if _, err := unselectedLeaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "ca-test.example"}); err == nil {
		t.Fatal("server certificate signed by an unmounted CA was trusted")
	}
}

// projectCAFiles reproduces Kubernetes' timestamp directory, ..data symlink,
// and per-key symlinks, so the test exercises the layout used by both source kinds.
func projectCAFiles(t *testing.T, files map[string][]byte) string {
	t.Helper()
	dir := t.TempDir()
	const revision = "..2026_10_31_00_00_00"
	if err := os.Mkdir(filepath.Join(dir, revision), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(revision, filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, revision, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..data", name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func testCAAndLeaf(t *testing.T, name string) ([]byte, *x509.Certificate) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	leafPublicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		DNSNames:     []string{"ca-test.example"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, leafPublicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), certificate
}
