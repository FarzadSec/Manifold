package service

import (
	"github.com/mhsanaei/3x-ui/v3/internal/egress"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
)

// SyncVpnPrivate has the engines outside Xray follow the setting for private networks, however it changed.
func SyncVpnPrivate() {
	allow, err := (&SettingService{}).GetVpnAllowPrivate()
	if err == nil {
		err = egress.AllowPrivate(allow)
	}
	if err != nil {
		logger.Warning("VPN users and private networks:", err)
	}
}
