package session

import (
	"encoding/gob"
	"net/http"
	"strings"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/util/crypto"
	"github.com/mhsanaei/3x-ui/v3/internal/web/clientip"

	"github.com/gin-contrib/sessions"
	"github.com/gin-gonic/gin"
)

const (
	loginUserKey      = "LOGIN_USER"
	loginEpochKey     = "LOGIN_EPOCH"
	loginTicketKey    = "LOGIN_TICKET"
	apiAuthUserKey    = "api_auth_user"
	cookieOptionsKey  = "session_cookie_options"
	sessionCookieName = "manifold"
	// What the cookie library itself allows when no session length is set.
	longestLogin = 30 * 24 * time.Hour
)

func init() {
	gob.Register(model.User{})
}

// UseCookieOptions sets how the session cookie is written, and by its MaxAge how long a sign-in lasts.
func UseCookieOptions(o sessions.Options) gin.HandlerFunc {
	return func(c *gin.Context) { c.Set(cookieOptionsKey, o) }
}

func cookieOptions(c *gin.Context) sessions.Options {
	v, _ := c.Get(cookieOptionsKey)
	o, ok := v.(sessions.Options)
	if !ok {
		o = sessions.Options{Path: c.GetString("base_path"), HttpOnly: true, SameSite: http.SameSiteLaxMode}
	}
	if o.Path == "" {
		o.Path = "/"
	}
	o.Secure = overHTTPS(c)
	return o
}

// overHTTPS reports whether the browser reached the panel over HTTPS, here or at a trusted proxy.
func overHTTPS(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	proto, _, _ := strings.Cut(c.GetHeader("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https") && clientip.ViaTrustedProxy(c)
}

func save(c *gin.Context, s sessions.Session) error {
	s.Options(cookieOptions(c))
	return s.Save()
}

// SetLoginUser signs the account in. The cookie carries a ticket the database keeps too, so
// taking the ticket away ends every copy of the cookie.
func SetLoginUser(c *gin.Context, user *model.User) error {
	if user == nil {
		return nil
	}
	s := sessions.Default(c)
	dropTicket(s)
	ticket, err := newToken()
	if err != nil {
		return err
	}
	lasts := time.Duration(cookieOptions(c).MaxAge) * time.Second
	if lasts <= 0 {
		lasts = longestLogin
	}
	now := time.Now()
	db := database.GetDB()
	if db == nil {
		return http.ErrServerClosed
	}
	if err := db.Where("expires_at <= ?", now.UnixMilli()).Delete(&model.AdminSession{}).Error; err != nil {
		logger.Warning("session: failed to clear ended sign-ins:", err)
	}
	row := model.AdminSession{TicketHash: crypto.HashTokenSHA256(ticket), UserId: user.Id, ExpiresAt: now.Add(lasts).UnixMilli()}
	if err := db.Create(&row).Error; err != nil {
		return err
	}
	// Anyone can mint the anonymous session this request carried and plant it in a browser,
	// so nothing in it, the CSRF token above all, outlives the privilege change.
	s.Clear()
	s.Set(loginUserKey, user.Id)
	s.Set(loginEpochKey, user.LoginEpoch)
	s.Set(loginTicketKey, ticket)
	return save(c, s)
}

// dropTicket ends the sign-in this session carries, for every copy of its cookie.
func dropTicket(s sessions.Session) {
	ticket, _ := s.Get(loginTicketKey).(string)
	db := database.GetDB()
	if ticket == "" || db == nil {
		return
	}
	if err := db.Where("ticket_hash = ?", crypto.HashTokenSHA256(ticket)).Delete(&model.AdminSession{}).Error; err != nil {
		logger.Warning("session: failed to end a sign-in:", err)
	}
}

func SetAPIAuthUser(c *gin.Context, user *model.User) {
	if user == nil {
		return
	}
	c.Set(apiAuthUserKey, user)
}

func GetLoginUser(c *gin.Context) *model.User {
	if v, ok := c.Get(apiAuthUserKey); ok {
		if u, ok2 := v.(*model.User); ok2 {
			return u
		}
	}
	s := sessions.Default(c)
	if s.Get(loginUserKey) == nil {
		return nil
	}
	login, ok := loginOf(s)
	if !ok {
		forget(c, s)
		return nil
	}
	user := login.User()
	if user == nil {
		forget(c, s)
	}
	return user
}

func forget(c *gin.Context, s sessions.Session) {
	s.Delete(loginUserKey)
	s.Delete(loginEpochKey)
	s.Delete(loginTicketKey)
	if err := save(c, s); err != nil {
		logger.Warning("session: failed to drop an ended sign-in:", err)
	}
}

// Login names one sign-in, for a connection that outlives the request it came with.
type Login struct {
	userID int
	epoch  int64
	ticket string
}

// CurrentLogin is the sign-in this request's cookie carries.
func CurrentLogin(c *gin.Context) Login {
	login, _ := loginOf(sessions.Default(c))
	return login
}

// loginOf reads the sign-in out of the cookie; one from before tickets were kept is no sign-in.
func loginOf(s sessions.Session) (Login, bool) {
	userID, ok := sessionUserID(s.Get(loginUserKey))
	epoch, epochOK := sessionEpoch(s.Get(loginEpochKey))
	ticket, _ := s.Get(loginTicketKey).(string)
	return Login{userID: userID, epoch: epoch, ticket: ticket}, ok && epochOK && ticket != ""
}

// User is the account behind the sign-in, or nil once it was signed out, ran out or lost its
// account, or the account's sessions were ended.
func (l Login) User() *model.User {
	if l.ticket == "" {
		return nil
	}
	db := database.GetDB()
	if db == nil {
		return nil
	}
	var row model.AdminSession
	err := db.Where("ticket_hash = ? AND user_id = ? AND expires_at > ?",
		crypto.HashTokenSHA256(l.ticket), l.userID, time.Now().UnixMilli()).Limit(1).Find(&row).Error
	if err != nil {
		logger.Warning("session: failed to look up a sign-in:", err)
		return nil
	}
	if row.Id == 0 {
		return nil
	}
	user, err := getUserByID(l.userID)
	if err != nil {
		logger.Warning("session: failed to load user:", err)
		return nil
	}
	if user.LoginEpoch != l.epoch {
		return nil
	}
	return user
}

func sessionEpoch(cookieVal any) (int64, bool) {
	switch v := cookieVal.(type) {
	case nil:
		return 0, true
	case int64:
		return v, true
	case int:
		return int64(v), true
	default:
		return 0, false
	}
}

func IsLogin(c *gin.Context) bool {
	return GetLoginUser(c) != nil
}

func sessionUserID(obj any) (int, bool) {
	id, ok := obj.(int)
	return id, ok && id > 0
}

func getUserByID(id int) (*model.User, error) {
	db := database.GetDB()
	if db == nil {
		return nil, http.ErrServerClosed
	}
	user := &model.User{}
	if err := db.Model(model.User{}).Where("id = ?", id).First(user).Error; err != nil {
		return nil, err
	}
	return user, nil
}

// ClearSession signs this session out: the browser drops its cookie and a copy of it is void.
func ClearSession(c *gin.Context) error {
	s := sessions.Default(c)
	dropTicket(s)
	s.Clear()
	options := cookieOptions(c)
	options.MaxAge = -1
	s.Options(options)
	if err := s.Save(); err != nil {
		return err
	}
	if options.Path != "/" {
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     sessionCookieName,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			Expires:  time.Unix(0, 0),
			HttpOnly: true,
			Secure:   options.Secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
	return nil
}
