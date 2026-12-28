package httpegress

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
	"unicode/utf16"
)

// Where systems keep their roots as one PEM file.
var rootFiles = []string{
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Ubuntu, Alpine
	"/etc/pki/tls/certs/ca-bundle.crt",   // Fedora, RHEL
	"/etc/ssl/ca-bundle.pem",             // openSUSE
	"/etc/ssl/cert.pem",                  // macOS, BSD
}

// systemRoots returns the roots as PEM. Go does not export its pool, so they are
// read from the usual files. There is none on Windows.
func systemRoots() []byte {
	files := rootFiles
	if f := os.Getenv("SSL_CERT_FILE"); f != "" {
		files = append([]string{f}, files...)
	}
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil && len(b) > 0 {
			return b
		}
	}
	return nil
}

// WriteBundle writes the system roots and the certificate of the CA to file.
// Variables such as SSL_CERT_FILE replace the roots, so both have to be in it.
func (c *CA) WriteBundle(file string) error {
	roots := systemRoots()
	if roots == nil && runtime.GOOS != "windows" {
		return fmt.Errorf("write certificate bundle: no system roots found")
	}
	b := append(append(roots, '\n'), c.CertPEM()...)
	if err := os.WriteFile(file, b, 0o644); err != nil {
		return fmt.Errorf("write certificate bundle: %w", err)
	}
	return nil
}

// WriteTruststore writes the same certificates as a Java keystore (JKS), which
// every Java version reads. It replaces the truststore of the JDK. The format is
// the one of sun.security.provider.JavaKeyStore in OpenJDK.
func (c *CA) WriteTruststore(file string) error {
	certs := [][]byte{c.cert.Raw}
	for rest := systemRoots(); ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			break
		}
		if _, err := x509.ParseCertificate(block.Bytes); block.Type == "CERTIFICATE" && err == nil {
			certs = append(certs, block.Bytes)
		}
	}
	str := func(b []byte, s string) []byte {
		return append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
	}
	b := binary.BigEndian.AppendUint32(nil, 0xfeedfeed)
	b = binary.BigEndian.AppendUint32(b, 2) // version
	b = binary.BigEndian.AppendUint32(b, uint32(len(certs)))
	for i, cert := range certs {
		b = binary.BigEndian.AppendUint32(b, 2) // a trusted certificate
		b = str(b, "ca"+strconv.Itoa(i))
		b = binary.BigEndian.AppendUint64(b, uint64(time.Now().UnixMilli()))
		b = str(b, "X.509")
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(cert))), cert...)
	}
	// The digest covers the password in UTF-16, a fixed phrase and the content.
	var sum []byte
	for _, u := range utf16.Encode([]rune(trustPassword)) {
		sum = binary.BigEndian.AppendUint16(sum, u)
	}
	sum = append(append(sum, "Mighty Aphrodite"...), b...)
	digest := sha1.Sum(sum)
	if err := os.WriteFile(file, append(b, digest[:]...), 0o644); err != nil {
		return fmt.Errorf("write truststore: %w", err)
	}
	return nil
}
