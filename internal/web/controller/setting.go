package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/subtheme"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/access"
	"github.com/mhsanaei/3x-ui/v3/internal/web/entity"
	"github.com/mhsanaei/3x-ui/v3/internal/web/middleware"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/discord"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/email"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
	"github.com/mhsanaei/3x-ui/v3/internal/web/session"

	"github.com/gin-gonic/gin"
)

// updateUserForm represents the form for updating user credentials.
type updateUserForm struct {
	OldUsername   string `json:"oldUsername" form:"oldUsername"`
	OldPassword   string `json:"oldPassword" form:"oldPassword"`
	NewUsername   string `json:"newUsername" form:"newUsername"`
	NewPassword   string `json:"newPassword" form:"newPassword"`
	TwoFactorCode string `json:"twoFactorCode" form:"twoFactorCode"`
}

// updateSettingForm carries the persisted settings plus request-scoped fields
// that must never land in the settings table: the explicit clear flags for
// redacted secrets (a blank secret alone means "unchanged", so clearing needs
// its own signal — see #5724).
type updateSettingForm struct {
	entity.AllSetting
	// Two-factor is not changed here; a form that says nothing about it leaves it alone.
	TwoFactorEnable      *bool  `json:"twoFactorEnable" form:"twoFactorEnable"`
	TwoFactorToken       string `json:"twoFactorToken" form:"twoFactorToken"`
	ClearTgBotToken      bool   `json:"clearTgBotToken" form:"clearTgBotToken"`
	ClearLdapPassword    bool   `json:"clearLdapPassword" form:"clearLdapPassword"`
	ClearSmtpPassword    bool   `json:"clearSmtpPassword" form:"clearSmtpPassword"`
	ClearDiscordBotToken bool   `json:"clearDiscordBotToken" form:"clearDiscordBotToken"`
}

type subThemeForm struct {
	Name string `json:"name" form:"name"`
}

type validateRegexForm struct {
	Regex string `json:"regex" form:"regex"`
}

// SettingController handles settings and user management operations.
type SettingController struct {
	settingService  service.SettingService
	userService     panel.UserService
	panelService    panel.PanelService
	apiTokenService panel.ApiTokenService
	xrayService     service.XrayService
}

// NewSettingController creates a new SettingController and initializes its routes.
func NewSettingController(g *gin.RouterGroup) *SettingController {
	a := &SettingController{}
	a.initRouter(g)
	return a
}

// initRouter sets up the routes for settings management.
func (a *SettingController) initRouter(g *gin.RouterGroup) {
	g = g.Group("/setting")

	g.POST("/all", a.getAllSetting)
	g.POST("/defaultSettings", a.getDefaultSettings)
	g.POST("/factoryDefaults", a.getFactoryDefaults)
	g.POST("/update", a.updateSetting)
	g.POST("/validateRegex", a.validateRegex)
	g.POST("/updateUser", a.updateUser)
	g.POST("/restartPanel", a.restartPanel)
	g.GET("/getDefaultJsonConfig", a.getDefaultXrayConfig)
	g.GET("/apiTokens", a.listApiTokens)
	g.POST("/apiTokens/create", a.createApiToken)
	g.POST("/apiTokens/delete/:id", a.deleteApiToken)
	g.POST("/apiTokens/setEnabled/:id", a.setApiTokenEnabled)
	g.POST("/testSmtp", a.testSmtp)
	g.POST("/testTgBot", a.testTgBot)
	g.POST("/tgBotCapabilities", a.tgBotCapabilities)
	g.POST("/testDiscord", a.testDiscord)
	g.GET("/subThemes", a.listSubThemes)
	g.GET("/subThemes/catalog", a.subThemeCatalog)
	g.POST("/subThemes/install", a.installSubTheme)
	g.POST("/subThemes/remove", a.removeSubTheme)
}

func (a *SettingController) validateRegex(c *gin.Context) {
	form := &validateRegexForm{}
	if err := c.ShouldBind(form); err != nil {
		pureJsonMsg(c, http.StatusOK, false, err.Error())
		return
	}
	if err := service.ValidateRegex(form.Regex); err != nil {
		pureJsonMsg(c, http.StatusOK, false, err.Error())
		return
	}
	pureJsonMsg(c, http.StatusOK, true, "")
}

// getAllSetting retrieves all current settings as the browser-safe view:
// secret values are redacted and surfaced as has* presence flags instead.
func (a *SettingController) getAllSetting(c *gin.Context) {
	allSetting, err := a.settingService.GetAllSettingView(session.GetLoginUser(c).Id)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, allSetting, nil)
}

// getDefaultSettings retrieves the default settings based on the host.
func (a *SettingController) getDefaultSettings(c *gin.Context) {
	result, err := a.settingService.GetDefaultSettings(c.Request.Host)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, result, nil)
}

func (a *SettingController) getFactoryDefaults(c *gin.Context) {
	jsonObj(c, a.settingService.GetFactoryDefaults(), nil)
}

// updateSetting updates all settings with the provided data.
func (a *SettingController) updateSetting(c *gin.Context) {
	form, ok := middleware.BindAndValidate[updateSettingForm](c)
	if !ok {
		return
	}
	allSetting := &form.AllSetting
	clears := service.SecretClears{
		TgBotToken:      form.ClearTgBotToken,
		LdapPassword:    form.ClearLdapPassword,
		SmtpPassword:    form.ClearSmtpPassword,
		DiscordBotToken: form.ClearDiscordBotToken,
	}
	if err := a.checkMayChangeSettings(c, form, clears); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	oldPanelOutbound, _ := a.settingService.GetPanelOutbound()
	oldTgEnable, _ := a.settingService.GetTgbotEnabled()
	oldTgToken, _ := a.settingService.GetTgBotToken()
	oldTgChatId, _ := a.settingService.GetTgBotChatId()
	oldTgAPIServer, _ := a.settingService.GetTgBotAPIServer()
	oldDiscordEnable, _ := a.settingService.GetDiscordBotEnable()
	oldDiscordToken, _ := a.settingService.GetDiscordBotToken()
	oldDiscordChannelId, _ := a.settingService.GetDiscordChannelId()
	oldDiscordRunTime, _ := a.settingService.GetDiscordRunTime()
	err := a.settingService.UpdateAllSetting(allSetting, clears)
	if err == nil && form.PanelOutbound != oldPanelOutbound {
		// The egress bridge lives in the generated config; reconcile the
		// running core. One SOCKS inbound plus one routing rule — both
		// hot-appliable, so this normally does not restart Xray.
		if applyErr := a.xrayService.RestartXray(false); applyErr != nil {
			logger.Warning("apply panel outbound change failed:", applyErr)
		}
	}
	// UpdateAllSetting already restored a redacted-blank token, so allSetting.TgBotToken is the effective value to compare.
	if err == nil && reloadTgbotFunc != nil {
		tgChanged := oldTgEnable != allSetting.TgBotEnable ||
			(allSetting.TgBotEnable && (oldTgToken != allSetting.TgBotToken ||
				oldTgChatId != allSetting.TgBotChatId ||
				oldTgAPIServer != allSetting.TgBotAPIServer))
		if tgChanged {
			reloadTgbotFunc()
		}
	}
	if err == nil && reloadDiscordFunc != nil {
		discordChanged := oldDiscordEnable != allSetting.DiscordBotEnable ||
			oldDiscordRunTime != allSetting.DiscordRunTime ||
			(allSetting.DiscordBotEnable && (oldDiscordToken != allSetting.DiscordBotToken ||
				oldDiscordChannelId != allSetting.DiscordChannelId))
		if discordChanged {
			reloadDiscordFunc()
		}
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
}

// checkMayChangeSettings refuses what the settings form carries but settings:write does not reach:
// the account's two-factor, and what decides who runs the panel or where its secrets go.
func (a *SettingController) checkMayChangeSettings(c *gin.Context, form *updateSettingForm, clears service.SecretClears) error {
	enabled, secret, err := a.settingService.AccountTwoFactor(session.GetLoginUser(c).Id)
	if err != nil {
		return err
	}
	submitted := strings.TrimSpace(form.TwoFactorToken)
	if form.TwoFactorEnable != nil && *form.TwoFactorEnable != enabled || submitted != "" && submitted != secret {
		return common.NewError("two-factor is switched under My account, with the current password")
	}
	if access.ActorFrom(c).FullAdmin() {
		return nil
	}
	changed, err := a.settingService.FullAdminChanges(&form.AllSetting, clears)
	if err != nil {
		return err
	}
	if len(changed) > 0 {
		return common.NewError("only an account that manages the admins changes " + strings.Join(changed, ", "))
	}
	return nil
}

// updateUser updates the current user's username and password.
func (a *SettingController) updateUser(c *gin.Context) {
	form := &updateUserForm{}
	err := c.ShouldBind(form)
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	if access.ActorFrom(c).ViaToken {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifyUserError"), errors.New("the password is changed from the account's own login, not with a token"))
		return
	}
	user := session.GetLoginUser(c)
	if user.Username != form.OldUsername || a.userService.ConfirmPassword(user, form.OldPassword) != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifyUserError"), errors.New(I18nWeb(c, "pages.settings.toasts.originalUserPassIncorrect")))
		return
	}
	if form.NewUsername == "" || form.NewPassword == "" {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifyUserError"), errors.New(I18nWeb(c, "pages.settings.toasts.userPassMustBeNotEmpty")))
		return
	}
	if err := a.settingService.VerifyTwoFactorCode(user.Id, form.TwoFactorCode); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifyUserError"), err)
		return
	}
	err = a.userService.UpdateUser(user.Id, form.NewUsername, form.NewPassword)
	if err == nil {
		user.Username = form.NewUsername
		user.LoginEpoch++
		user.Password, _ = crypto.HashPasswordAsBcrypt(form.NewPassword)
		if saveErr := session.SetLoginUser(c, user); saveErr != nil {
			err = saveErr
		}
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifyUser"), err)
}

// restartPanel restarts the panel service after a delay.
func (a *SettingController) restartPanel(c *gin.Context) {
	err := a.panelService.RestartPanel(time.Second * 3)
	jsonMsg(c, I18nWeb(c, "pages.settings.restartPanelSuccess"), err)
}

// getDefaultXrayConfig retrieves the default Xray configuration.
func (a *SettingController) getDefaultXrayConfig(c *gin.Context) {
	defaultJsonConfig, err := a.settingService.GetDefaultXrayConfig()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, defaultJsonConfig, nil)
}

type apiTokenCreateForm struct {
	Name      string `json:"name" form:"name"`
	Scope     string `json:"scope" form:"scope"`
	ExpiresAt int64  `json:"expiresAt" form:"expiresAt"`
	// An admin-scope token acts as UserId (the creator when 0), narrowed by Tier and Permissions.
	UserId       int      `json:"userId" form:"userId"`
	Tier         string   `json:"tier" form:"tier"`
	Permissions  []string `json:"permissions" form:"permissions"`
	RateLimit    int      `json:"rateLimit" form:"rateLimit"`
	ValidityDays int      `json:"validityDays" form:"validityDays"`
	// MaxRequests caps the token's requests over its life; DeleteOnLimit removes it at the cap.
	MaxRequests   int64 `json:"maxRequests" form:"maxRequests"`
	DeleteOnLimit bool  `json:"deleteOnLimit" form:"deleteOnLimit"`
}

type apiTokenEnabledForm struct {
	Enabled       bool   `json:"enabled" form:"enabled"`
	ExpectedScope string `json:"expectedScope" form:"expectedScope"`
}

type apiTokenScopeForm struct {
	ExpectedScope string `json:"expectedScope" form:"expectedScope"`
}

func (a *SettingController) listApiTokens(c *gin.Context) {
	rows, err := a.apiTokenService.ListFor(access.ActorFrom(c))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.getSettings"), err)
		return
	}
	jsonObj(c, rows, nil)
}

func (a *SettingController) createApiToken(c *gin.Context) {
	form := &apiTokenCreateForm{}
	if err := c.ShouldBind(form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	if form.ValidityDays > 0 {
		form.ExpiresAt = time.Now().Add(time.Duration(form.ValidityDays) * 24 * time.Hour).UnixMilli()
	}
	actor := access.ActorFrom(c)
	var row *panel.ApiTokenView
	scope, err := panel.NormalizeScope(form.Scope)
	switch {
	case err != nil:
	case scope == model.ApiScopeAdmin:
		ta := panel.TokenAccess{
			UserId: form.UserId, Tier: form.Tier, Permissions: form.Permissions, RateLimit: form.RateLimit,
			MaxRequests: form.MaxRequests, DeleteOnLimit: form.DeleteOnLimit,
		}
		if ta.UserId == 0 {
			ta.UserId = session.GetLoginUser(c).Id
		}
		if err = a.apiTokenService.CheckGrant(actor, ta, form.ExpiresAt); err == nil {
			row, err = a.apiTokenService.CreateBound(form.Name, form.ExpiresAt, ta)
		}
	default:
		if err = a.apiTokenService.CheckMachineGrant(actor, mayGrantScope(actor, scope), form.ExpiresAt); err == nil {
			row, err = a.apiTokenService.Create(form.Name, scope, form.ExpiresAt)
		}
	}
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	jsonObj(c, row, nil)
}

func (a *SettingController) deleteApiToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	form := &apiTokenScopeForm{}
	if bindErr := c.ShouldBind(form); bindErr != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), bindErr)
		return
	}
	err = a.apiTokenService.CheckMine(access.ActorFrom(c), id)
	if err == nil {
		err = a.apiTokenService.DeleteExpectedScope(id, form.ExpectedScope)
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
}

func (a *SettingController) setApiTokenEnabled(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
		return
	}
	form := &apiTokenEnabledForm{}
	if bindErr := c.ShouldBind(form); bindErr != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), bindErr)
		return
	}
	err = a.apiTokenService.CheckMine(access.ActorFrom(c), id)
	if err == nil {
		err = a.apiTokenService.SetEnabledExpectedScope(id, form.ExpectedScope, form.Enabled)
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.toasts.modifySettings"), err)
}

func (a *SettingController) testSmtp(c *gin.Context) {
	if emailService == nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.smtpNotInitialized"), errors.New("email service not available"))
		return
	}
	logger.Info("SMTP test: starting...")
	result := emailService.TestConnection()
	if !result.Success {
		logger.Warning("SMTP test failed at", result.Stage+":", result.Message)
		c.JSON(200, gin.H{
			"success": false,
			"stage":   result.Stage,
			"msg":     result.Message,
		})
		return
	}
	logger.Info("SMTP test: success")
	c.JSON(200, gin.H{
		"success": true,
		"stage":   result.Stage,
		"msg":     result.Message,
	})
}

func (a *SettingController) testTgBot(c *gin.Context) {
	enabled, err := a.settingService.GetTgbotEnabled()
	if err != nil || !enabled {
		jsonMsg(c, I18nWeb(c, "pages.settings.tgBotNotEnabled"), errors.New("telegram bot disabled"))
		return
	}
	// Import tgbot package would create a circular dependency, so we call
	// the test through the global function registered at startup.
	if testTgFunc != nil {
		if err := testTgFunc(); err != nil {
			jsonMsg(c, I18nWeb(c, "pages.settings.tgTestFailed")+": "+err.Error(), err)
			return
		}
		jsonMsg(c, I18nWeb(c, "pages.settings.tgTestSuccess"), nil)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.tgBotNotRunning"), errors.New("bot not started"))
}

// tgBotCapabilities reports what the bot can do. Inline mode is a BotFather
// switch the API can read but never set, so the panel warns when lists can't open.
func (a *SettingController) tgBotCapabilities(c *gin.Context) {
	enabled, err := a.settingService.GetTgbotEnabled()
	if err != nil || !enabled {
		jsonMsg(c, I18nWeb(c, "pages.settings.tgBotNotEnabled"), errors.New("telegram bot disabled"))
		return
	}
	if tgCapsFunc == nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.tgBotNotRunning"), errors.New("bot not started"))
		return
	}
	caps, err := tgCapsFunc()
	if err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.tgTestFailed")+": "+err.Error(), err)
		return
	}
	jsonObj(c, caps, nil)
}

// TgBotCapabilities is the browser-safe shape of the bot's own capabilities.
type TgBotCapabilities struct {
	InlineEnabled bool `json:"inlineEnabled" example:"true"`
	// GroupPrivacy off means the bot reads every group message; when it is on,
	// a bare /start in a group is invisible to the bot.
	GroupPrivacy bool   `json:"groupPrivacy" example:"false"`
	Username     string `json:"username" example:"manifold_bot"`
	Running      bool   `json:"running" example:"true"`
}

// tgCapsFunc is wired from the web layer; importing tgbot here is circular.
var tgCapsFunc func() (TgBotCapabilities, error)

// SetTgBotCapsFunc registers the capability probe.
func SetTgBotCapsFunc(fn func() (TgBotCapabilities, error)) { tgCapsFunc = fn }

// testTgFunc is set from web layer to test Telegram sending without circular imports.
var testTgFunc func() error

// SetTestTgFunc registers the function used to test Telegram sending.
func SetTestTgFunc(fn func() error) { testTgFunc = fn }

// reloadTgbotFunc is wired from the web layer; importing tgbot here would be a circular dependency.
var reloadTgbotFunc func()

func SetReloadTgbotFunc(fn func()) { reloadTgbotFunc = fn }

// emailService is set from web layer.
var emailService *email.EmailService

// SetEmailService registers the email service for test endpoints.
func SetEmailService(s *email.EmailService) { emailService = s }

// reloadDiscordFunc is wired from the web layer to reschedule or cancel Discord notify job.
var reloadDiscordFunc func()

func SetReloadDiscordFunc(fn func()) { reloadDiscordFunc = fn }

// discordService is set from web layer.
var discordService *discord.DiscordService

// SetDiscordService registers the Discord service for test endpoints.
func SetDiscordService(s *discord.DiscordService) { discordService = s }

func (a *SettingController) testDiscord(c *gin.Context) {
	if discordService == nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.discordNotInitialized"), errors.New("discord service not available"))
		return
	}
	enabled, err := a.settingService.GetDiscordBotEnable()
	if err != nil || !enabled {
		jsonMsg(c, I18nWeb(c, "pages.settings.discordBotNotEnabled"), errors.New("discord bot disabled"))
		return
	}
	if err := discordService.SendTest(c.Request.Context()); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.discordTestFailed")+": "+err.Error(), err)
		return
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.discordTestSuccess"), nil)
}

func (a *SettingController) listSubThemes(c *gin.Context) {
	jsonObj(c, subtheme.List(), nil)
}

// subThemeCatalog reads the theme catalogue through the panel's egress proxy.
func (a *SettingController) subThemeCatalog(c *gin.Context) {
	catalogURL, _ := a.settingService.GetSubThemeCatalogURL()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	themes, err := subtheme.FetchCatalog(ctx, a.settingService.NewProxiedHTTPClient(20*time.Second), catalogURL)
	jsonMsgObj(c, I18nWeb(c, "pages.settings.subThemeCatalog"), themes, err)
}

func (a *SettingController) installSubTheme(c *gin.Context) {
	form := &subThemeForm{}
	if err := c.ShouldBind(form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.subThemeInstall"), err)
		return
	}
	catalogURL, _ := a.settingService.GetSubThemeCatalogURL()
	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Minute)
	defer cancel()
	theme, err := subtheme.Install(ctx, a.settingService.NewProxiedHTTPClient(time.Minute), catalogURL, form.Name)
	jsonMsgObj(c, I18nWeb(c, "pages.settings.subThemeInstall"), theme, err)
}

// removeSubTheme deletes an installed theme; the page goes back to the panel's own
// when that theme was the one in use.
func (a *SettingController) removeSubTheme(c *gin.Context) {
	form := &subThemeForm{}
	if err := c.ShouldBind(form); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.subThemeRemove"), err)
		return
	}
	if err := subtheme.Remove(form.Name); err != nil {
		jsonMsg(c, I18nWeb(c, "pages.settings.subThemeRemove"), err)
		return
	}
	if current, _ := a.settingService.GetSubTheme(); current == subtheme.InstalledPrefix+form.Name {
		if err := a.settingService.SetSubTheme(""); err != nil {
			jsonMsg(c, I18nWeb(c, "pages.settings.subThemeRemove"), err)
			return
		}
	}
	jsonMsg(c, I18nWeb(c, "pages.settings.subThemeRemove"), nil)
}
