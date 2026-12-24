package sub

import (
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

const browserLinkScheme = "browser://"

// AppBrowserProxy is an HTTPS proxy a browser dials by itself, with a login of this device alone.
// LocationID is absent when its inbound serves no location.
type AppBrowserProxy struct {
	LocationID *int   `json:"locationId,omitempty" example:"1"`
	Name       string `json:"name" example:"Germany"`
	Host       string `json:"host" example:"de.example.com"`
	Port       int    `json:"port" example:"443"`
	Username   string `json:"username" example:"ZGFuYQ.0123456789abcdef"`
	Password   string `json:"password" example:"kq3v9X2mB7sT1wYcE5rL8uJ0aH4nG6dF-_pZoQiMxVs"`
}

// genBrowserLink names the proxy for each advertised endpoint, for the signed-in app alone: no
// other app dials one, and the login in it is made for the device that asks.
func (s *SubService) genBrowserLink(inbound *model.Inbound, email string) string {
	if inbound.Protocol != model.Browser || !s.signedInApp || s.appDevice == "" {
		return ""
	}
	server := browserproxy.ServerOf(inbound.Settings)
	client, ok := s.clientForLink(inbound, email)
	if server == nil || !ok || client.Password == "" {
		return ""
	}
	name, secret := browserproxy.DeviceLogin(client.Email, client.Password, s.appDevice)
	endpoints := s.advertisedEndpoints(inbound)
	links := make([]string, 0, len(endpoints))
	for _, e := range endpoints {
		host := e.Address
		if e.ep == nil {
			// Without a host of its own the inbound is reached at the name its certificate is for.
			host = server.Domain
		}
		link := url.URL{Scheme: "browser", User: url.UserPassword(name, secret), Host: net.JoinHostPort(host, strconv.Itoa(e.Port)), Fragment: s.endpointRemark(inbound, email, e.ep, "")}
		links = append(links, link.String())
	}
	return strings.Join(links, "\n")
}

// takeBrowserProxies moves the browser proxies out of the configs, which older apps would try to run.
func takeBrowserProxies(configs []AppConfig) ([]AppConfig, []AppBrowserProxy) {
	kept, proxies := make([]AppConfig, 0, len(configs)), []AppBrowserProxy{}
	for _, cfg := range configs {
		if !strings.HasPrefix(cfg.Link, browserLinkScheme) {
			kept = append(kept, cfg)
			continue
		}
		link, err := url.Parse(cfg.Link)
		if err != nil {
			continue
		}
		port, _ := strconv.Atoi(link.Port())
		secret, _ := link.User.Password()
		proxies = append(proxies, AppBrowserProxy{
			LocationID: cfg.LocationID, Name: cfg.Name, Host: link.Hostname(), Port: port, Username: link.User.Username(), Password: secret,
		})
	}
	return kept, proxies
}
