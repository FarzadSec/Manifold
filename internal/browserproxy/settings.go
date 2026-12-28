// Package browserproxy serves "browser" inbounds: an HTTPS proxy a web browser dials by itself, so
// the DT Connect extension can put the browser alone behind the VPN, without any program beside it.
package browserproxy

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// Protocol is the inbound's name in the panel, in seats and in what a node says it can serve.
const Protocol = string(model.Browser)

// Server is what an admin sets on a browser inbound.
type Server struct {
	// Domain is the name browsers dial; they accept the proxy only when its certificate names it.
	Domain          string `json:"domain" example:"de.example.com"`
	CertificateFile string `json:"certificateFile" example:"/etc/manifold/certs/de/fullchain.pem"`
	KeyFile         string `json:"keyFile" example:"/etc/manifold/certs/de/privkey.pem"`
}

type inboundSettings struct {
	Server  *Server        `json:"server"`
	Clients []model.Client `json:"clients"`
}

// ServerOf reads the server part of an inbound's settings; nil when it has none.
func ServerOf(settings string) *Server {
	var parsed struct {
		Server *Server `json:"server"`
	}
	if json.Unmarshal([]byte(settings), &parsed) != nil {
		return nil
	}
	return parsed.Server
}

// NormalizeSettings trims and checks the server part of settings and leaves the rest as it is.
func NormalizeSettings(settings string) (string, *Server, error) {
	all := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(settings), &all); err != nil {
		return "", nil, fmt.Errorf("the inbound's settings cannot be read: %w", err)
	}
	server := ServerOf(settings)
	if server == nil {
		return "", nil, errors.New("a browser inbound needs a domain and its certificate")
	}
	server.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(server.Domain), "."))
	server.CertificateFile = strings.TrimSpace(server.CertificateFile)
	server.KeyFile = strings.TrimSpace(server.KeyFile)
	if !isHost(server.Domain) {
		return "", nil, errors.New("give the domain browsers connect to, such as de.example.com")
	}
	if server.CertificateFile == "" || server.KeyFile == "" {
		return "", nil, errors.New("a browser accepts the proxy only with a certificate: choose one, or give its two files")
	}
	raw, err := json.Marshal(server)
	if err != nil {
		return "", nil, err
	}
	all["server"] = raw
	out, err := json.MarshalIndent(all, "", "  ")
	return string(out), server, err
}

// CheckCertificate reports why a browser would refuse the proxy with this certificate.
func (s *Server) CheckCertificate() error {
	pair, err := tls.LoadX509KeyPair(s.CertificateFile, s.KeyFile)
	if err != nil {
		return fmt.Errorf("the certificate cannot be used: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return fmt.Errorf("the certificate cannot be read: %w", err)
	}
	if err := leaf.VerifyHostname(s.Domain); err != nil {
		return fmt.Errorf("the certificate is not for %s: %w", s.Domain, err)
	}
	return nil
}

// isHost reports a DNS name with a dot in it, or an IP address: certificates are issued for both.
func isHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return true
}

// User is one account the proxy serves.
type User struct {
	Name     string
	Password string
	// MaxSessions caps the account's devices, over every engine; zero means no cap.
	MaxSessions int
	// Mbps is the account's speed limit in each direction; zero means none.
	Mbps int
	// MaxAddresses caps the public addresses its browsers on this server come from at once; zero means none.
	MaxAddresses int
}

// Instance is the desired runtime configuration of one browser inbound.
type Instance struct {
	Id              int
	Tag             string
	Domain          string
	Listen          string
	Port            int
	CertificateFile string
	KeyFile         string
	Users           []User
}

// InstanceFromInbound derives the proxy to run from a browser inbound, with one user per enabled
// client; without any it still runs, so a switched-off account is told so.
func InstanceFromInbound(ib *model.Inbound) (Instance, bool) {
	if ib == nil || ib.Protocol != model.Browser {
		return Instance{}, false
	}
	var parsed inboundSettings
	if json.Unmarshal([]byte(ib.Settings), &parsed) != nil || parsed.Server == nil || parsed.Server.CertificateFile == "" || parsed.Server.KeyFile == "" {
		return Instance{}, false
	}
	listen := strings.Trim(strings.TrimSpace(ib.Listen), "[]")
	if listen != "" && net.ParseIP(listen) == nil {
		return Instance{}, false
	}
	users := make([]User, 0, len(parsed.Clients))
	for _, c := range parsed.Clients {
		if c.Enable && c.Email != "" && c.Password != "" {
			user := User{Name: c.Email, Password: c.Password, MaxSessions: max(c.UserLimit, 0), Mbps: max(c.SpeedLimit, 0)}
			// A plan sold by its IP limit alone is held to it here too, so a browser is no way around it.
			if user.MaxSessions == 0 {
				user.MaxAddresses = max(c.LimitIP, 0)
			}
			users = append(users, user)
		}
	}
	return Instance{
		Id: ib.Id, Tag: ib.Tag, Domain: parsed.Server.Domain, Listen: listen, Port: ib.Port,
		CertificateFile: parsed.Server.CertificateFile, KeyFile: parsed.Server.KeyFile, Users: users,
	}, true
}

// structure moves with everything only a new listener can apply.
func (inst Instance) structure() string {
	return strings.Join([]string{inst.Domain, inst.Listen, fmt.Sprint(inst.Port), inst.CertificateFile, inst.KeyFile}, "\x00")
}
