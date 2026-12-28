package service

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func certPEM(der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func pinOf(cert tls.Certificate) string {
	sum := sha256.Sum256(cert.Certificate[0])
	return base64.StdEncoding.EncodeToString(sum[:])
}

// issueCert makes a certificate for names and addresses, signed by ca or by itself without one.
func issueCert(t *testing.T, ca *tls.Certificate, isCA bool, names []string, ips ...net.IP) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<62))
	tmpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "bench test"}, DNSNames: names, IPAddresses: ips,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: isCA, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	parent, signer := tmpl, any(key)
	if ca != nil {
		if parent, err = x509.ParseCertificate(ca.Certificate[0]); err != nil {
			t.Fatal(err)
		}
		signer = ca.PrivateKey
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tlsPanel answers bench calls with cert and remembers the token it was given.
func tlsPanel(t *testing.T, cert tls.Certificate, token *string) string {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*token = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv.URL + "/"
}

// The system's trusted certificates are read once per process, so the tests that need one of their
// own there run in a child.
func withTrustedCA(t *testing.T, run func(t *testing.T, ca tls.Certificate)) {
	t.Helper()
	if dir := os.Getenv("XUI_BENCH_TLS_CA"); dir != "" {
		ca, err := tls.LoadX509KeyPair(filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key"))
		if err != nil {
			t.Fatal(err)
		}
		run(t, ca)
		return
	}
	dir := t.TempDir()
	ca := issueCert(t, nil, true, nil)
	key, err := x509.MarshalPKCS8PrivateKey(ca.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"ca.crt": certPEM(ca.Certificate[0]), "ca.key": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^"+t.Name()+"$", "-test.v")
	child.Env = append(os.Environ(), "XUI_BENCH_TLS_CA="+dir, "SSL_CERT_FILE="+filepath.Join(dir, "ca.crt"), "SSL_CERT_DIR="+dir)
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// INFRA-03: Go sends no server name for an IP address, and the check that followed a wrong pin then
// took any trusted certificate for any domain: whoever sat on the path was given the test's token.
func TestBenchTokenGoesOnlyToTheCertificateOfTheLink(t *testing.T) {
	withTrustedCA(t, func(t *testing.T, ca tls.Certificate) {
		loopback := net.IPv4(127, 0, 0, 1)
		own := issueCert(t, nil, false, nil, loopback)
		stranger := issueCert(t, &ca, false, []string{"attacker.example"})
		trusted := issueCert(t, &ca, false, nil, loopback)
		for name, tc := range map[string]struct {
			shown tls.Certificate
			pin   string
			want  string
		}{
			"pinned, self-signed":                       {own, pinOf(own), ""},
			"pinned, a trusted one of another domain":   {stranger, pinOf(own), "not the one the link was made with"},
			"pinned, a trusted one of this address":     {trusted, pinOf(own), "not the one the link was made with"},
			"no pin, trusted for this address":          {trusted, "", ""},
			"no pin, a trusted one of another domain":   {stranger, "", "cannot validate certificate for 127.0.0.1"},
			"no pin, self-signed":                       {own, "", "certificate signed by unknown authority"},
			"a pin that is none, trusted by the system": {trusted, "nonsense", "cannot be compared"},
		} {
			t.Run(name, func(t *testing.T) {
				token := ""
				peer := benchPeer{base: tlsPanel(t, tc.shown, &token), token: "bench-token", client: benchHTTPClient(tc.pin)}
				err := peer.call(context.Background(), BenchPeerHello, struct{}{}, nil)
				if tc.want == "" {
					if err != nil || token != "Bearer bench-token" {
						t.Fatalf("refused the right panel: %v", err)
					}
					return
				}
				if err == nil || !strings.Contains(err.Error(), tc.want) || token != "" {
					t.Fatalf("error %v, want one with %q; the server was given %q", err, tc.want, token)
				}
			})
		}
	})
}

// A panel behind a CDN is reached at a certificate that is not its own file, which a link must not pin.
func TestBenchLinkPinsOnlyTheCertificateThatIsShown(t *testing.T) {
	withTrustedCA(t, func(t *testing.T, ca tls.Certificate) {
		setupConflictDB(t)
		loopback := net.IPv4(127, 0, 0, 1)
		own, cdn := issueCert(t, nil, false, nil, loopback), issueCert(t, &ca, false, nil, loopback)
		file := filepath.Join(t.TempDir(), "panel.crt")
		if err := os.WriteFile(file, certPEM(own.Certificate[0]), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := (&SettingService{}).SetCertFile(file); err != nil {
			t.Fatal(err)
		}
		ignored := ""
		for name, tc := range map[string]struct{ url, want string }{
			"the panel itself":        {tlsPanel(t, own, &ignored), pinOf(own)},
			"a proxy before it":       {tlsPanel(t, cdn, &ignored), ""},
			"an address out of reach": {"https://127.0.0.1:1/", pinOf(own)},
			"a stranger":              {tlsPanel(t, issueCert(t, nil, false, nil, loopback), &ignored), pinOf(own)},
		} {
			if _, pin, err := benchPanelURL(tc.url); err != nil || pin != tc.want {
				t.Errorf("%s: pin %q (%v), want %q", name, pin, err, tc.want)
			}
		}
	})
}
