package job

import "github.com/mhsanaei/3x-ui/v3/internal/logger"

// StoreStoppedTraffic saves what the stopped core had counted since the last run; call it
// after stopping the core, which reads its counters first.
func (j *XrayTrafficJob) StoreStoppedTraffic() {
	if !j.xrayService.HasXrayTraffic() {
		return
	}
	traffics, clientTraffics, err := j.xrayService.GetXrayTraffic()
	if err != nil {
		return
	}
	if _, _, err := j.inboundService.AddTraffic(traffics, clientTraffics); err != nil {
		logger.Warning("add inbound traffic of the stopped core failed:", err)
	}
	if err, _ := j.outboundService.AddTraffic(traffics, clientTraffics); err != nil {
		logger.Warning("add outbound traffic of the stopped core failed:", err)
	}
}
