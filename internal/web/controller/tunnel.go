package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/tunnel"
	"github.com/mhsanaei/3x-ui/v3/internal/web/entity"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"

	"github.com/gin-gonic/gin"
)

// TunnelController serves the tunnels between this server and others, the relays
// this panel manages, and the tunnel tests between two servers.
type TunnelController struct {
	tunnelService service.TunnelService
	benchService  service.TunnelBenchService
}

// NewTunnelController registers the tunnel routes on g.
func NewTunnelController(g *gin.RouterGroup) *TunnelController {
	a := &TunnelController{}
	g.Use(func(c *gin.Context) {
		c.Header(service.VersionHeader, config.GetProductVersion())
		c.Header(service.TunnelFeaturesHeader, service.TunnelFeatures)
	})
	g.GET("/list", a.list)
	g.GET("/status", a.status)
	g.GET("/history", a.history)
	g.GET("/suggest", a.suggest)
	g.GET("/inboundPorts", a.inboundPorts)
	g.POST("/check", a.check)
	g.POST("/add", a.add)
	g.POST("/update/:id", a.update)
	g.POST("/del/:id", a.del)
	g.POST("/pairing/:id", a.pairing)
	g.GET("/ports/:id", a.ports)
	g.POST("/ports/:id/check", a.checkPorts)
	g.POST("/import", a.importCode)
	g.POST("/import/check", a.checkImport)
	g.POST("/withdraw", a.withdraw)
	g.POST("/resync", a.resync)
	g.GET("/engines", a.engines)
	g.POST("/helpers/install", a.installHelper)
	g.GET("/upgrades", a.upgrades)
	g.POST("/upgrade", a.upgrade)
	g.GET("/relays", a.relays)
	g.POST("/relays/add", a.addRelay)
	g.POST("/relays/update/:id", a.updateRelay)
	g.POST("/relays/del/:id", a.delRelay)
	g.GET("/relays/:id/tunnels", a.relayTunnels)
	g.GET("/relays/:id/groups", a.relayGroups)
	g.GET("/groups", a.groups)
	g.GET("/groups/status", a.groupsLive)
	g.POST("/groups/save", a.saveGroup)
	g.POST("/groups/del/:id", a.delGroup)
	g.POST("/groups/import", a.importGroup)
	g.POST("/groups/withdraw", a.withdrawGroup)
	g.POST("/groups/drain/:id", a.drainGroup)
	g.POST("/groups/cut", a.cutGroup)
	g.GET("/bench/state", a.benchState)
	g.GET("/bench/history", a.benchHistory)
	g.GET("/bench/report/:id", a.benchReport)
	g.GET("/bench/created/:id", a.benchCreated)
	g.POST("/bench/create", a.benchCreate)
	g.POST("/bench/link", a.benchLink)
	g.POST("/bench/start", a.benchStart)
	g.POST("/bench/cancel", a.benchCancel)
	g.POST("/bench/del/:id", a.benchDelete)
	g.POST("/bench/peer/:op", a.benchPeer)
	return a
}

func (a *TunnelController) benchState(c *gin.Context) {
	jsonObj(c, a.benchService.State(), nil)
}

func (a *TunnelController) benchHistory(c *gin.Context) {
	rows, err := a.benchService.History()
	jsonObj(c, rows, err)
}

func (a *TunnelController) benchReport(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	r, err := a.benchService.Report(id)
	jsonObj(c, r, err)
}

func (a *TunnelController) benchLink(c *gin.Context) {
	var req service.TunnelBenchLinkRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.bench.linkFailed"), err)
		return
	}
	link, err := a.benchService.MakeLink(req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.bench.linkFailed"), err)
		return
	}
	jsonObj(c, link, nil)
}

func (a *TunnelController) benchStart(c *gin.Context) {
	var req service.TunnelBenchStartRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.bench.startFailed"), err)
		return
	}
	r, err := a.benchService.Start(req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.bench.startFailed"), err)
		return
	}
	jsonObj(c, r, nil)
}

// benchCreate makes a tunnel from one result of a test, with the settings it was measured with.
func (a *TunnelController) benchCreate(c *gin.Context) {
	var req service.TunnelBenchCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	made, err := a.benchService.Create(req)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.tunnels.saved"), made, nil)
}

func (a *TunnelController) benchCreated(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	ends, err := a.benchService.Created(id)
	jsonObj(c, ends, err)
}

func (a *TunnelController) benchCancel(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "pages.tunnels.bench.cancelled"), a.benchService.Cancel())
}

func (a *TunnelController) benchDelete(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.tunnels.deleted"), a.benchService.Delete(id))
}

// benchPeer serves the other server of a test, and only it: the link's credential is
// the one way in, and its errors go back undecorated for that server to show.
func (a *TunnelController) benchPeer(c *gin.Context) {
	if scope, _ := c.Get("api_token_scope"); scope != model.ApiScopeTunnelBench {
		c.AbortWithStatusJSON(http.StatusForbidden, entity.Msg{Msg: "only the other server of a tunnel test calls this"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<20))
	if err != nil {
		c.JSON(http.StatusRequestEntityTooLarge, entity.Msg{Msg: err.Error()})
		return
	}
	obj, err := a.benchService.Peer(c.Param("op"), body)
	switch {
	case errors.Is(err, service.ErrTunnelBenchGone):
		c.JSON(http.StatusGone, entity.Msg{Msg: err.Error()})
	case err != nil:
		c.JSON(http.StatusOK, entity.Msg{Msg: err.Error()})
	default:
		c.JSON(http.StatusOK, entity.Msg{Success: true, Obj: obj})
	}
}

func (a *TunnelController) groups(c *gin.Context) {
	rows, err := a.tunnelService.ListGroups()
	jsonObj(c, rows, err)
}

func (a *TunnelController) saveGroup(c *gin.Context) {
	var in struct {
		Id int `json:"id"`
		service.TunnelGroupRequest
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.groups.saveFailed"), err)
		return
	}
	view, err := a.tunnelService.SaveGroup(in.Id, in.TunnelGroupRequest)
	answerSave(c, view, err, "pages.tunnels.groups.saved", "pages.tunnels.groups.saveFailed")
}

func (a *TunnelController) delGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	answer(c, a.tunnelService.DeleteGroup(id), "pages.tunnels.deleted", "pages.tunnels.groups.deleteFailed")
}

// importGroup takes a group the managing panel places on this relay, as JSON in the form field group.
func (a *TunnelController) importGroup(c *gin.Context) {
	var placed service.PlacedTunnelGroup
	if err := json.Unmarshal([]byte(c.PostForm("group")), &placed); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.groups.saveFailed"), err)
		return
	}
	view, err := a.tunnelService.ImportGroup(placed)
	answerSave(c, view, err, "pages.tunnels.groups.saved", "pages.tunnels.groups.saveFailed")
}

func (a *TunnelController) withdrawGroup(c *gin.Context) {
	answer(c, a.tunnelService.WithdrawGroup(c.PostForm("pairId")), "pages.tunnels.deleted", "pages.tunnels.groups.deleteFailed")
}

// answer says what became of a request in the words of what became of it.
func answer(c *gin.Context, err error, done, failed string) {
	if err != nil {
		done = failed
	}
	jsonMsg(c, I18nWeb(c, done), err)
}

// answerSave answers a save with the row it made. One with an error beside the row was saved here
// and not on its relay, so only a save without a row failed.
func answerSave[T any](c *gin.Context, row *T, err error, saved, failed string) {
	if err != nil && row == nil {
		saved = failed
	}
	jsonMsgObj(c, I18nWeb(c, saved), row, err)
}

func (a *TunnelController) groupsLive(c *gin.Context) {
	rows, err := a.tunnelService.GroupsLive()
	jsonObj(c, rows, err)
}

func (a *TunnelController) relayGroups(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	rows, err := a.tunnelService.RelayGroupsLive(id)
	jsonObj(c, rows, err)
}

// drainGroup empties one tunnel of a group for maintenance, or takes it back in.
func (a *TunnelController) drainGroup(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.TunnelGroupDrain
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.groups.saveFailed"), err)
		return
	}
	view, err := a.tunnelService.DrainGroupMember(id, req)
	answerSave(c, view, err, "pages.tunnels.groups.saved", "pages.tunnels.groups.saveFailed")
}

// cutGroup is drainGroup's last step on the relay that runs the group, asked by the panel that placed it.
func (a *TunnelController) cutGroup(c *gin.Context) {
	answer(c, a.tunnelService.CutPlacedMember(c.PostForm("pairId"), c.PostForm("tunnel")), "pages.tunnels.groups.saved", "pages.tunnels.groups.saveFailed")
}

// ports lists a tunnel's forwards with what each carries now.
func (a *TunnelController) ports(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	rows, err := a.tunnelService.Ports(id, false)
	jsonObj(c, rows, err)
}

// checkPorts also tries whether what each forward leads to answers.
func (a *TunnelController) checkPorts(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	rows, err := a.tunnelService.Ports(id, true)
	jsonObj(c, rows, err)
}

// checkImport answers whether a pairing code could be imported here, before the managing panel saves.
func (a *TunnelController) checkImport(c *gin.Context) {
	jsonObj(c, a.tunnelService.CheckImport(c.PostForm("code")), nil)
}

func (a *TunnelController) engines(c *gin.Context) {
	jsonObj(c, a.tunnelService.Engines(), nil)
}

// installHelper takes a helper program's archive as a form: tool names it and archive is the file.
func (a *TunnelController) installHelper(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, tunnel.HelperArchiveMax+1<<20)
	file, _, err := c.Request.FormFile("archive")
	if err == nil {
		defer file.Close()
		err = a.tunnelService.InstallHelper(c.Request.FormValue("tool"), file)
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.helperRefused"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.tunnels.helperInstalled"), nil)
}

func (a *TunnelController) upgrades(c *gin.Context) {
	rows, err := a.tunnelService.Upgrades()
	jsonObj(c, rows, err)
}

// upgrade moves the tunnels of ids to BackPack 2, every one that can be when ids is empty.
func (a *TunnelController) upgrade(c *gin.Context) {
	var in struct {
		Ids []int `json:"ids"`
	}
	if err := c.ShouldBindJSON(&in); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	rows, err := a.tunnelService.Upgrade(in.Ids)
	jsonObj(c, rows, err)
}

func pathID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		jsonMsg(c, "id", err)
		return 0, false
	}
	return id, true
}

func (a *TunnelController) list(c *gin.Context) {
	views, err := a.tunnelService.List()
	jsonObj(c, views, err)
}

func (a *TunnelController) status(c *gin.Context) {
	jsonObj(c, a.tunnelService.Statuses(), nil)
}

// history serves the relay overview's charts: span 5m (the default) or 1h.
func (a *TunnelController) history(c *gin.Context) {
	h, err := a.tunnelService.History(c.Query("span"))
	jsonObj(c, h, err)
}

func (a *TunnelController) suggest(c *gin.Context) {
	s, err := a.tunnelService.Suggest()
	jsonObj(c, s, err)
}

func (a *TunnelController) inboundPorts(c *gin.Context) {
	ports, err := a.tunnelService.InboundPorts()
	jsonObj(c, ports, err)
}

// check answers what saving the form would do, before the admin saves it.
func (a *TunnelController) check(c *gin.Context) {
	var req service.TunnelCheckRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	jsonObj(c, a.tunnelService.Check(req), nil)
}

func (a *TunnelController) add(c *gin.Context) {
	var req service.TunnelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	v, err := a.tunnelService.Add(req)
	answerSave(c, v, err, "pages.tunnels.saved", "pages.tunnels.saveError")
}

func (a *TunnelController) update(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	var req service.TunnelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.tunnels.saveError"), err)
		return
	}
	v, err := a.tunnelService.Update(id, req)
	answerSave(c, v, err, "pages.tunnels.saved", "pages.tunnels.saveError")
}

func (a *TunnelController) del(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.tunnels.deleted"), a.tunnelService.Delete(id))
}

func (a *TunnelController) pairing(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	p, err := a.tunnelService.Pairing(id, c.PostForm("address"))
	jsonObj(c, p, err)
}

func (a *TunnelController) importCode(c *gin.Context) {
	v, err := a.tunnelService.Import(c.PostForm("code"))
	answerSave(c, v, err, "pages.tunnels.saved", "pages.tunnels.saveError")
}

func (a *TunnelController) withdraw(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "pages.tunnels.deleted"), a.tunnelService.Withdraw(c.PostForm("pairId")))
}

func (a *TunnelController) resync(c *gin.Context) {
	errs := a.tunnelService.Resync()
	failed := make([]string, 0, len(errs))
	for _, err := range errs {
		failed = append(failed, err.Error())
	}
	jsonObj(c, failed, nil)
}

func (a *TunnelController) relays(c *gin.Context) {
	rows, err := a.tunnelService.ListRelays()
	jsonObj(c, rows, err)
}

func (a *TunnelController) addRelay(c *gin.Context) {
	row, err := a.tunnelService.SaveRelay(0, c.PostForm("name"), c.PostForm("url"), c.PostForm("token"), c.PostForm("allowPlainHttp") == "true")
	jsonMsgObj(c, I18nWeb(c, "pages.tunnels.saved"), row, err)
}

func (a *TunnelController) updateRelay(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	row, err := a.tunnelService.SaveRelay(id, c.PostForm("name"), c.PostForm("url"), c.PostForm("token"), c.PostForm("allowPlainHttp") == "true")
	jsonMsgObj(c, I18nWeb(c, "pages.tunnels.saved"), row, err)
}

func (a *TunnelController) delRelay(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.tunnels.deleted"), a.tunnelService.DeleteRelay(id))
}

func (a *TunnelController) relayTunnels(c *gin.Context) {
	id, ok := pathID(c)
	if !ok {
		return
	}
	views, err := a.tunnelService.RelayStatuses(id)
	jsonObj(c, views, err)
}
