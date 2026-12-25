package controller

import (
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/browserproxy"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// seatPlanTTL is how long a node trusts its master's counts; past it the node counts its own seats.
const seatPlanTTL = 30 * time.Second

// SeatController serves a node's side of the user limit across servers.
type SeatController struct{ clientService service.ClientService }

func NewSeatController(g *gin.RouterGroup) *SeatController {
	a := &SeatController{}
	g.POST("/sync", a.sync)
	g.GET("/account/:email", a.account)
	g.POST("/end/:email", a.end)
	return a
}

// sync applies the master's plan and answers what this server holds and waits for after it.
func (a *SeatController) sync(c *gin.Context) {
	var plan seats.Plan
	if err := c.ShouldBindJSON(&plan); err != nil {
		jsonMsg(c, "seats", err)
		return
	}
	ledger := seats.Local()
	ledger.Follow(plan, time.Now().Add(seatPlanTTL))
	browsers := browserproxy.GetManager()
	browsers.SetSignedOut(browserproxy.MasterPanel, plan.SignedOut)
	report := ledger.Report()
	report.Browsers = browsers.Known()
	if !plan.Report {
		// A master older than reports reads the seats alone.
		jsonObj(c, report.Seats, nil)
		return
	}
	jsonObj(c, report, nil)
}

// account answers a master that shows its admin who is connected with an account here.
func (a *SeatController) account(c *gin.Context) {
	held, err := a.clientService.LocalSeats(c.Param("email"))
	jsonObj(c, held, err)
}

func (a *SeatController) end(c *gin.Context) {
	var req service.DisconnectRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, "seats", err)
		return
	}
	a.clientService.EndLocalSeat(c.Param("email"), req.ID)
	jsonObj(c, nil, nil)
}
