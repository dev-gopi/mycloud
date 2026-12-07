package hostagent

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestServerTLSRequiresAllowedClientCertificate(t *testing.T) {
	dir := t.TempDir()
	caCert, caKey := makeTestCA(t)
	serverCert, serverKey := makeTestLeaf(t, caCert, caKey, []string{"localhost"}, x509.ExtKeyUsageServerAuth)
	clientCert, clientKey := makeTestLeaf(t, caCert, caKey, []string{"mycloud-provisioner.local"}, x509.ExtKeyUsageClientAuth)
	blockedCert, blockedKey := makeTestLeaf(t, caCert, caKey, []string{"unapproved-worker.local"}, x509.ExtKeyUsageClientAuth)

	serverCertFile := filepath.Join(dir, "server.crt")
	serverKeyFile := filepath.Join(dir, "server.key")
	caFile := filepath.Join(dir, "ca.crt")
	clientCertFile := filepath.Join(dir, "client.crt")
	clientKeyFile := filepath.Join(dir, "client.key")
	blockedCertFile := filepath.Join(dir, "blocked.crt")
	blockedKeyFile := filepath.Join(dir, "blocked.key")
	writePEM(t, serverCertFile, "CERTIFICATE", serverCert)
	writePEM(t, serverKeyFile, "EC PRIVATE KEY", mustECPrivateKey(t, serverKey))
	writePEM(t, caFile, "CERTIFICATE", caCert)
	writePEM(t, clientCertFile, "CERTIFICATE", clientCert)
	writePEM(t, clientKeyFile, "EC PRIVATE KEY", mustECPrivateKey(t, clientKey))
	writePEM(t, blockedCertFile, "CERTIFICATE", blockedCert)
	writePEM(t, blockedKeyFile, "EC PRIVATE KEY", mustECPrivateKey(t, blockedKey))

	cfg := Config{ServerCertFile: serverCertFile, ServerKeyFile: serverKeyFile, ClientCAFile: caFile, AllowedClientDNS: []string{"mycloud-provisioner.local"}}
	tlsConfig, err := cfg.ServerTLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	server.TLS = tlsConfig
	server.StartTLS()
	defer server.Close()

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(mustRead(t, caFile)) {
		t.Fatal("failed to load test CA")
	}
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: []tls.Certificate{loadTestPair(t, clientCertFile, clientKeyFile)}}}}
	resp, err := client.Get(server.URL + "/livez")
	if err != nil {
		t.Fatalf("allowed client certificate was rejected: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", resp.StatusCode)
	}

	noCertClient := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}}
	if _, err := noCertClient.Get(server.URL + "/livez"); err == nil {
		t.Fatal("client without certificate must be rejected")
	}

	blockedClient := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, Certificates: []tls.Certificate{loadTestPair(t, blockedCertFile, blockedKeyFile)}}}}
	if _, err := blockedClient.Get(server.URL + "/livez"); err == nil {
		t.Fatal("signed but unapproved client DNS SAN must be rejected")
	}
}

func makeTestCA(t *testing.T) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func makeTestLeaf(t *testing.T, caDER []byte, caKey *ecdsa.PrivateKey, dnsNames []string, usage x509.ExtKeyUsage) ([]byte, *ecdsa.PrivateKey) {
	t.Helper()
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: dnsNames[0]}, DNSNames: dnsNames, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage}}
	if usage == x509.ExtKeyUsageServerAuth {
		template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return der, key
}

func mustECPrivateKey(t *testing.T, key *ecdsa.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

func writePEM(t *testing.T, path, kind string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
		t.Fatal(err)
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func loadTestPair(t *testing.T, certFile, keyFile string) tls.Certificate {
	t.Helper()
	pair, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}
