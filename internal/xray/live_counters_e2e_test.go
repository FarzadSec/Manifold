package xray

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestVisionDownloadIsCountedWhileItRuns drives a paced TLS 1.3 download through a VLESS Vision
// inbound the panel started. Xray used to splice it past its counters and add 100 % of it at the
// end: no live speed, no quota until then, and nothing billed when Xray restarted in between.
func TestVisionDownloadIsCountedWhileItRuns(t *testing.T) {
	bin := os.Getenv("XRAY_E2E_BINARY")
	if bin == "" {
		t.Skip("set XRAY_E2E_BINARY to an xray binary to run this test")
	}
	dir := t.TempDir()
	t.Setenv("XUI_BIN_FOLDER", dir)
	t.Setenv("XUI_LOG_FOLDER", dir)
	if err := os.Symlink(bin, filepath.Join(dir, GetBinaryName())); err != nil {
		t.Fatal(err)
	}
	cert, certPEM, keyPEM := selfSigned(t)

	const total, seconds = 24 << 20, 4
	origin := startPacedOrigin(t, cert, total, seconds)
	apiPort, visionPort, socksPort := freePort(t), freePort(t), freePort(t)
	const id = "11111111-2222-4333-8444-555555555555"
	server := fmt.Sprintf(`{
	 "api":{"services":["HandlerService","StatsService"],"tag":"api"},"stats":{},
	 "policy":{"levels":{"0":{"statsUserUplink":true,"statsUserDownlink":true}},"system":{"statsInboundUplink":true,"statsInboundDownlink":true}},
	 "inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"tunnel","settings":{"rewriteAddress":"127.0.0.1"},"tag":"api"},
	  {"listen":"127.0.0.1","port":%d,"protocol":"vless","tag":"vision","settings":{"decryption":"none","clients":[{"id":%q,"email":"u@vision","flow":"xtls-rprx-vision"}]},
	   "streamSettings":{"network":"raw","security":"tls","tlsSettings":{"certificates":[{"certificate":[%s],"key":[%s]}]}}}],
	 "outbounds":[{"protocol":"freedom","tag":"direct","settings":{"finalRules":[{"action":"allow"}]}}],
	 "routing":{"rules":[{"type":"field","inboundTag":["api"],"outboundTag":"api"}]}}`,
		apiPort, visionPort, id, jsonLines(t, certPEM), jsonLines(t, keyPEM))
	var cfg Config
	if err := json.Unmarshal([]byte(server), &cfg); err != nil {
		t.Fatal(err)
	}
	process := NewTestProcess(&cfg, filepath.Join(dir, "server.json"))
	if err := process.Start(); err != nil {
		t.Fatalf("start the panel's xray: %v", err)
	}
	defer func() { _ = process.Stop() }()

	pin := sha256.Sum256(cert.Certificate[0])
	client := fmt.Sprintf(`{"inbounds":[{"listen":"127.0.0.1","port":%d,"protocol":"socks"}],
	 "outbounds":[{"protocol":"vless","settings":{"vnext":[{"address":"127.0.0.1","port":%d,"users":[{"id":%q,"encryption":"none","flow":"xtls-rprx-vision"}]}]},
	  "streamSettings":{"network":"raw","security":"tls","tlsSettings":{"serverName":"lab.test","pinnedPeerCertSha256":%q}}}]}`,
		socksPort, visionPort, id, hex.EncodeToString(pin[:]))
	clientPath := filepath.Join(dir, "client.json")
	if err := os.WriteFile(clientPath, []byte(client), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "-c", clientPath)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
	for _, port := range []int{apiPort, visionPort, socksPort} {
		waitForPort(t, port)
	}

	api := XrayAPI{}
	if err := api.Init(apiPort); err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	waitForXrayAPIReady(t, &api, apiPort)
	if _, _, err := api.GetTraffic(); err != nil {
		t.Fatal(err)
	}

	received := make(chan int64, 1)
	go func() {
		proxy := &url.URL{Scheme: "socks5", Host: fmt.Sprintf("127.0.0.1:%d", socksPort)}
		transport := &http.Transport{Proxy: http.ProxyURL(proxy), TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}}
		resp, err := (&http.Client{Transport: transport}).Get(origin)
		if err != nil {
			t.Errorf("download: %v", err)
			received <- 0
			return
		}
		defer resp.Body.Close()
		n, _ := io.Copy(io.Discard, resp.Body)
		received <- n
	}()

	time.Sleep(seconds * time.Second / 2)
	_, midway, err := api.GetTraffic()
	if err != nil {
		t.Fatal(err)
	}
	got := <-received
	if got != total {
		t.Fatalf("downloaded %d bytes, want %d", got, total)
	}
	time.Sleep(200 * time.Millisecond)
	_, rest, err := api.GetTraffic()
	if err != nil {
		t.Fatal(err)
	}
	half, all := downOf(midway, "u@vision"), downOf(midway, "u@vision")+downOf(rest, "u@vision")
	if half < total/4 {
		t.Fatalf("half way through a %d byte download the user's counter had %d", total, half)
	}
	if all < total || all > total+total/50 {
		t.Fatalf("counted %d bytes for a %d byte download", all, total)
	}
}

func downOf(rows []*ClientTraffic, email string) int64 {
	for _, row := range rows {
		if row.Email == email {
			return row.Down
		}
	}
	return 0
}

func jsonLines(t *testing.T, text []byte) string {
	t.Helper()
	b, err := json.Marshal(string(text))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func selfSigned(t *testing.T) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "lab.test"}, DNSNames: []string{"lab.test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert, certPEM, keyPEM
}

// startPacedOrigin serves total bytes over the given seconds, TLS 1.3 only, since Vision hands
// nothing below that to the kernel.
func startPacedOrigin(t *testing.T, cert tls.Certificate, total, seconds int) string {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(total))
		const steps = 100
		chunk := make([]byte, total/steps)
		for sent := 0; sent < total; {
			n, err := w.Write(chunk[:min(len(chunk), total-sent)])
			if err != nil {
				return
			}
			sent += n
			_ = http.NewResponseController(w).Flush()
			time.Sleep(time.Duration(seconds) * time.Second / steps)
		}
	})}
	go func() {
		_ = server.Serve(tls.NewListener(listener, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"}}))
	}()
	t.Cleanup(func() { _ = server.Close() })
	return "https://" + listener.Addr().String() + "/"
}
