// Package job provides background job implementations for the 3x-ui web panel,
// including traffic monitoring, system checks, and periodic maintenance tasks.
package job

import (
	"errors"

	"github.com/mhsanaei/3x-ui/v3/internal/eventbus"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/upkeep"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// EventBus is set from web layer to publish events.
var EventBus *eventbus.Bus

// xrayCore is what the health check needs of the Xray service.
type xrayCore interface {
	DidXrayCrash() bool
	GetXrayResult() string
	RestartXray(isForce bool) error
}

// CheckXrayRunningJob monitors Xray process health and restarts it if it crashes.
type CheckXrayRunningJob struct {
	core      xrayCore
	checkTime int
	// upkeep spaces the restarts of a core that keeps dying; there is one core, so one entry.
	upkeep *upkeep.Tracker
}

const theCore, anyConfig = 0, ""

// NewCheckXrayRunningJob creates a new Xray health check job instance.
func NewCheckXrayRunningJob() *CheckXrayRunningJob {
	return &CheckXrayRunningJob{core: &service.XrayService{}, upkeep: upkeep.New()}
}

// Run restarts Xray once two checks in a row found it down: at once the first time, then
// after 10, 20, 40 and every 60 seconds for as long as it does not stay up for a minute.
func (j *CheckXrayRunningJob) Run() {
	if !j.core.DidXrayCrash() {
		j.checkTime = 0
		return
	}
	j.checkTime++
	if j.checkTime < 2 {
		return
	}
	if j.checkTime == 2 {
		j.upkeep.Failed(theCore, anyConfig, errors.New(j.core.GetXrayResult()))
	}
	if !j.upkeep.Due(theCore, anyConfig) {
		return
	}
	j.checkTime = 0
	if err := j.core.RestartXray(false); err != nil {
		logger.Error("Restart xray failed:", err)
		return
	}
	j.upkeep.Started(theCore, anyConfig)
}
