package service

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"
)

// KeepOwnClients leaves on each inbound only the users the account owns, in its settings and in its
// statistics; the inbounds must be the caller's own copies.
func KeepOwnClients(ownerID int, inbounds ...*model.Inbound) error {
	owned, err := OwnedEmailSet(ownerID)
	if err != nil {
		return err
	}
	for _, ib := range inbounds {
		if ib.Settings, err = settingsOfClients(ib.Settings, owned); err != nil {
			return err
		}
		ib.ClientStats = slices.DeleteFunc(slices.Clone(ib.ClientStats), func(st xray.ClientTraffic) bool {
			return !owned[strings.ToLower(st.Email)]
		})
	}
	return nil
}

func settingsOfClients(settings string, emails map[string]bool) (string, error) {
	if strings.TrimSpace(settings) == "" {
		return settings, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(settings), &fields); err != nil {
		return "", common.NewError("the inbound's settings are not readable: ", err)
	}
	if fields["clients"] == nil {
		return settings, nil
	}
	var clients []json.RawMessage
	if err := json.Unmarshal(fields["clients"], &clients); err != nil {
		return "", common.NewError("the inbound's users are not readable: ", err)
	}
	kept := make([]json.RawMessage, 0, len(clients))
	for _, raw := range clients {
		var client struct {
			Email string `json:"email"`
		}
		if json.Unmarshal(raw, &client) == nil && emails[strings.ToLower(client.Email)] {
			kept = append(kept, raw)
		}
	}
	var err error
	if fields["clients"], err = json.Marshal(kept); err != nil {
		return "", err
	}
	out, err := json.MarshalIndent(fields, "", "  ")
	return string(out), err
}

// NamesClients reports whether an inbound somebody sends brings users along.
func (s *InboundService) NamesClients(inbound *model.Inbound) (bool, error) {
	clients, err := s.GetClients(inbound)
	return len(clients) > 0, err
}

// GetOwnedLinks is GetAllInboundLinks for the users one account owns.
func (s *InboundService) GetOwnedLinks(host string, ownerID int) ([]string, error) {
	var emails []string
	if err := database.GetDB().Model(&model.ClientRecord{}).Where("owner_id = ?", ownerID).
		Order("email").Pluck("email", &emails).Error; err != nil {
		return nil, err
	}
	links := []string{}
	for _, email := range emails {
		own, err := s.GetAllClientLinks(host, email)
		if err != nil {
			return nil, err
		}
		links = append(links, own...)
	}
	return links, nil
}
