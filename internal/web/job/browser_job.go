package job

import (
	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// BrowserJob keeps the browser inbounds' proxies in line with the panel and stores
// what their accounts used.
type BrowserJob struct {
	inboundService service.InboundService
	appService     service.AppService
	settingService service.SettingService
}

func NewBrowserJob() *BrowserJob {
	return new(BrowserJob)
}

func (j *BrowserJob) Run() {
	desired, err := j.inboundService.DesiredBrowserInstances()
	if err != nil {
		logger.Warning("browser job: get desired instances failed:", err)
		return
	}
	activeTags := make([]string, 0, len(desired))
	for _, inst := range desired {
		activeTags = append(activeTags, inst.Tag)
	}
	if own, err := service.TrustedInfrastructure(); err == nil {
		browserproxy.SetInfrastructure(own)
	}
	if allowed, err := j.settingService.GetIpLimitAllowlist(); err == nil {
		browserproxy.SetIPLimitAllowlist(parseIpLimitAllowlist(allowed).asPrefixes())
	}
	if allowed, err := j.settingService.GetAppBrowserOldExtensions(); err == nil {
		browserproxy.AllowOldExtensions(allowed)
	}
	browserproxy.GetManager().Reconcile(desired)
	j.endSignedOut()
	online := j.storeTraffic()
	j.inboundService.RefreshLocalOnlineClients(online, activeTags)
}

// endSignedOut shuts out the browsers whose device was removed from its account or signed out.
func (j *BrowserJob) endSignedOut() {
	manager := browserproxy.GetManager()
	signedOut, err := j.appService.SignedOutBrowsers(manager.Known())
	if err != nil {
		logger.Warning("browser job: reading the signed-in devices failed:", err)
		return
	}
	manager.SetSignedOut(browserproxy.ThisPanel, signedOut)
}

// StoreStoppedTraffic saves what the proxies' sessions used until now.
func (j *BrowserJob) StoreStoppedTraffic() {
	j.storeTraffic()
}

func (j *BrowserJob) storeTraffic() []string {
	used, online := browserproxy.GetManager().CollectTraffic()
	rows := make([]engineTraffic, 0, len(used))
	for _, u := range used {
		rows = append(rows, engineTraffic(u))
	}
	storeEngineTraffic(&j.inboundService, "browser", rows, online)
	return online
}

// BrowserAccessJob gives every user the browser inbounds while the app's setting asks for it.
type BrowserAccessJob struct {
	appService  service.AppService
	xrayService service.XrayService
	lastErr     string
}

func NewBrowserAccessJob() *BrowserAccessJob {
	return new(BrowserAccessJob)
}

func (j *BrowserAccessJob) Run() {
	needRestart, err := j.appService.GiveBrowserAccess()
	if needRestart {
		j.xrayService.SetToNeedRestart()
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	// The same failure every half minute would bury the log.
	if msg != "" && msg != j.lastErr {
		logger.Warning("browser access:", msg)
	}
	j.lastErr = msg
}
