package controller

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/subguide"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
)

// multipartOverhead is what a form adds around one uploaded file.
const multipartOverhead = 1 << 20

// uploadStallTimeout ends an upload that sent nothing for this long; one that keeps sending may take
// longer than the panel's timeouts for a whole request.
const uploadStallTimeout = 30 * time.Second

// SubGuideController edits the connection guide of the subscription page and its uploads.
type SubGuideController struct {
	guideService   service.SubGuideService
	settingService service.SettingService
}

// GuideView is the whole guide for the editor: every section, the uploads and the upload size limit.
type GuideView struct {
	Sections    []service.GuideSection `json:"sections"`
	Media       []model.SubGuideMedia  `json:"media"`
	MaxUploadMB int                    `json:"maxUploadMB" example:"100"`
}

// GuideSectionSave is one section to store; Blocks are ignored by reset.
type GuideSectionSave struct {
	Tab      string                `json:"tab" example:"wireguard"`
	Platform string                `json:"platform" example:"android"`
	Lang     string                `json:"lang" example:"fa"`
	Blocks   []subguide.GuideBlock `json:"blocks"`
}

func NewSubGuideController(g *gin.RouterGroup) *SubGuideController {
	a := &SubGuideController{}
	g.GET("", a.view)
	g.POST("/save", a.save)
	g.POST("/reset", a.reset)
	g.POST("/media/upload", a.upload)
	g.POST("/media/del/:name", a.deleteMedia)
	g.GET("/media/:name", a.media)
	return a
}

func (a *SubGuideController) guideView() (GuideView, error) {
	sections, err := a.guideService.Sections()
	if err != nil {
		return GuideView{}, err
	}
	media, err := a.guideService.Media()
	if err != nil {
		return GuideView{}, err
	}
	maxMB, err := a.settingService.GetSubGuideMaxUploadMB()
	return GuideView{Sections: sections, Media: media, MaxUploadMB: maxMB}, err
}

func (a *SubGuideController) view(c *gin.Context) {
	view, err := a.guideView()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.load"), err)
		return
	}
	jsonObj(c, view, nil)
}

func (a *SubGuideController) save(c *gin.Context) {
	var req GuideSectionSave
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.save"), err)
		return
	}
	if err := a.guideService.Save(req.Tab, req.Platform, req.Lang, req.Blocks); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.save"), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.saved"), nil)
}

func (a *SubGuideController) reset(c *gin.Context) {
	var req GuideSectionSave
	if err := c.ShouldBindJSON(&req); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.save"), err)
		return
	}
	if err := a.guideService.Reset(req.Tab, req.Platform, req.Lang); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.save"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.settings.guide.toasts.reset"), subguide.Default(req.Tab, req.Platform, req.Lang), nil)
}

func (a *SubGuideController) upload(c *gin.Context) {
	maxMB, err := a.settingService.GetSubGuideMaxUploadMB()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.upload"), err)
		return
	}
	maxBytes := int64(maxMB) << 20
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes+multipartOverhead)
	c.Request.Body = &whileArriving{ReadCloser: c.Request.Body, conn: http.NewResponseController(c.Writer)}
	media, err := a.saveUploadedFile(c.Request, maxBytes)
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		err = service.ErrGuideMediaTooLarge
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.upload"), err)
		return
	}
	jsonMsgObj(c, I18nWeb(c, "pages.settings.guide.toasts.uploaded"), media, nil)
}

// whileArriving moves the connection's deadlines on with every read, so the answer can still be sent.
type whileArriving struct {
	io.ReadCloser
	conn *http.ResponseController
}

func (w *whileArriving) Read(p []byte) (int, error) {
	until := time.Now().Add(uploadStallTimeout)
	_ = w.conn.SetReadDeadline(until)
	_ = w.conn.SetWriteDeadline(until)
	return w.ReadCloser.Read(p)
}

// saveUploadedFile stores the form's "file" part as it arrives: a video may be far larger than the
// memory a parsed form would hold it in.
func (a *SubGuideController) saveUploadedFile(r *http.Request, maxBytes int64) (model.SubGuideMedia, error) {
	parts, err := r.MultipartReader()
	if err != nil {
		return model.SubGuideMedia{}, err
	}
	for {
		part, err := parts.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = http.ErrMissingFile
			}
			return model.SubGuideMedia{}, err
		}
		if part.FormName() == "file" && part.FileName() != "" {
			defer part.Close()
			return a.guideService.SaveMedia(part, part.FileName(), maxBytes)
		}
		_ = part.Close()
	}
}

func (a *SubGuideController) deleteMedia(c *gin.Context) {
	jsonMsg(c, I18nWeb(c, "pages.settings.guide.toasts.deleted"), a.guideService.DeleteMedia(c.Param("name")))
}

// media serves an upload to the editor's preview, with range requests for the video player.
func (a *SubGuideController) media(c *gin.Context) {
	a.guideService.ServeMedia(c.Writer, c.Request, c.Param("name"))
}
