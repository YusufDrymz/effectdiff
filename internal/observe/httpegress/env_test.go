package httpegress

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestEnvAndFiles(t *testing.T) {
	env := Env("/tmp/ca bundle.pem", "/tmp/trust.jks", "http://127.0.0.1:8080")
	for _, want := range []string{
		"HTTP_PROXY=http://127.0.0.1:8080", "https_proxy=http://127.0.0.1:8080", "NODE_USE_ENV_PROXY=1",
		"SSL_CERT_FILE=/tmp/ca bundle.pem", "NO_PROXY=localhost,127.0.0.1,::1",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %s", want)
		}
	}
	java := env[len(env)-1]
	for _, want := range []string{"JAVA_TOOL_OPTIONS=", "-Dhttps.proxyHost=127.0.0.1", "-Dhttps.proxyPort=8080", `trustStore="/tmp/trust.jks"`} {
		if !strings.Contains(java, want) {
			t.Errorf("%s misses %s", java, want)
		}
	}
	if slices.ContainsFunc(Env("", "", "http://127.0.0.1:1"), func(v string) bool { return strings.HasPrefix(v, "SSL_CERT_FILE") }) {
		t.Error("a certificate variable without a file")
	}

	ca, err := NewCA()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bundle := filepath.Join(dir, "ca.pem")
	if err := ca.WriteBundle(bundle); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(bundle)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(b) || !strings.HasSuffix(string(b), string(ca.CertPEM())) {
		t.Error("the bundle misses certificates")
	}
	leaf, err := ca.leaf("api.example.com")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := ca.leaf("api.example.com"); again != leaf {
		t.Error("the certificate was made twice")
	}
	if _, err := leaf.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "api.example.com"}); err != nil {
		t.Error(err)
	}
	if err := ca.WriteTruststore(filepath.Join(dir, "trust.jks")); err != nil {
		t.Fatal(err)
	}
}
