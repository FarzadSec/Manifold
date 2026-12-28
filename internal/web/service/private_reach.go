package service

import (
	"errors"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/util/netsafe"
)

// ErrPrivateReachNeedsFullAdmin refuses to lift the SSRF guard for an account that does not run the panel.
var ErrPrivateReachNeedsFullAdmin = errors.New("only an account that runs the panel lets it reach a private or internal address")

// LiftsPrivateGuard reports whether saving rawURL with allowPrivate on subscription id (0 for a new one)
// opens private addresses the stored row does not already reach: an allowance stays with its own URL.
func (s *OutboundSubscriptionService) LiftsPrivateGuard(id int, rawURL string, allowPrivate bool) (bool, error) {
	if !allowPrivate {
		return false, nil
	}
	if id == 0 {
		return true, nil
	}
	stored, err := s.Get(id)
	if err != nil {
		return false, err
	}
	clean, err := SanitizeHTTPURL(rawURL)
	return err != nil || !stored.AllowPrivate || clean != stored.Url, nil
}

// LiftsPrivateGuard reports whether req, for node id (0 for none stored), opens private addresses the
// stored node does not already reach: an allowance stays with its own address and port.
func (s *NodeService) LiftsPrivateGuard(id int, req *NodeMutationRequest) (bool, error) {
	if req == nil || !req.AllowPrivateAddress {
		return false, nil
	}
	if id == 0 {
		return true, nil
	}
	stored, err := s.GetById(id)
	if err != nil {
		return false, err
	}
	addr, err := netsafe.NormalizeHost(req.Address)
	return err != nil || !stored.AllowPrivateAddress || !strings.EqualFold(addr, stored.Address) || req.Port != stored.Port, nil
}
