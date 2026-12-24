package job

import (
	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/l2tp"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/openvpn"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/wgquick"
)

// quotaClose is how much is left of a quota when OpenVPN's counters are read ahead of time.
const quotaClose = 128 << 20

// QuotaWatchJob ends an account at its quota between two collections of its engines' traffic: at
// ten seconds apart a fast user took hundreds of megabytes more than the plan sold.
type QuotaWatchJob struct {
	unbilled []func() map[string]int64
	store    []func()
	look     func()
	left     func(unbilled map[string]int64) (map[string]int64, error)
}

func NewQuotaWatchJob(openvpnJob *OpenVPNJob, wireguardJob *WireGuardJob, l2tpJob *L2TPJob, browserJob *BrowserJob) *QuotaWatchJob {
	return &QuotaWatchJob{
		unbilled: []func() map[string]int64{openvpn.GetManager().Unbilled, wgquick.GetManager().Unbilled, l2tp.GetManager().Unbilled, browserproxy.GetManager().Unbilled},
		store:    []func(){openvpnJob.StoreStoppedTraffic, wireguardJob.StoreStoppedTraffic, l2tpJob.StoreStoppedTraffic, browserJob.StoreStoppedTraffic},
		look:     openvpn.GetManager().Look,
		left:     (&service.InboundService{}).QuotaLeft,
	}
}

func (j *QuotaWatchJob) Run() {
	used := map[string]int64{}
	for _, unbilled := range j.unbilled {
		for email, bytes := range unbilled() {
			used[email] += bytes
		}
	}
	if len(used) == 0 {
		return
	}
	left, err := j.left(used)
	if err != nil {
		logger.Warning("quota watch:", err)
		return
	}
	spent, closing := false, false
	for _, bytes := range left {
		spent = spent || bytes <= 0
		closing = closing || bytes < quotaClose
	}
	if spent {
		for _, store := range j.store {
			store()
		}
	}
	if closing {
		j.look()
	}
}
