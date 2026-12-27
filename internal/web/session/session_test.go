package session

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

// signInPanel is a panel with one account whose cookie store is the one the panel uses.
type signInPanel struct {
	router *gin.Engine
	user   model.User
}

func newSignInPanel(t *testing.T) *signInPanel {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x.db"))
	p := &signInPanel{router: gin.New(), user: model.User{Username: "seller", Password: "hash", LoginEpoch: 4}}
	if err := database.GetDB().Create(&p.user).Error; err != nil {
		t.Fatal(err)
	}
	p.router.Use(sessions.Sessions(sessionCookieName, cookie.NewStore([]byte("01234567890123456789012345678901"))))
	p.router.Use(UseCookieOptions(sessions.Options{Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 3600}))
	p.router.GET("/csrf", func(c *gin.Context) {
		token, _ := EnsureCSRFToken(c)
		c.String(http.StatusOK, token)
	})
	p.router.GET("/login", func(c *gin.Context) {
		var user model.User
		if err := database.GetDB().First(&user, p.user.Id).Error; err != nil {
			t.Error(err)
		}
		if err := SetLoginUser(c, &user); err != nil {
			t.Error(err)
		}
	})
	p.router.GET("/logout", func(c *gin.Context) {
		if err := ClearSession(c); err != nil {
			t.Error(err)
		}
	})
	p.router.GET("/me", func(c *gin.Context) {
		if user := GetLoginUser(c); user != nil {
			c.String(http.StatusOK, user.Username)
		}
	})
	return p
}

func (p *signInPanel) get(path string, cookies []*http.Cookie, change ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	for _, f := range change {
		f(req)
	}
	rec := httptest.NewRecorder()
	p.router.ServeHTTP(rec, req)
	return rec
}

// A copied cookie has to end with the sign-in it was copied from: the browser forgetting its own
// cookie at sign-out, at the age limit or after a password change does nothing about the copy.
func TestACopiedCookieEndsWithTheSignIn(t *testing.T) {
	ends := map[string]func(t *testing.T, p *signInPanel, cookies []*http.Cookie){
		"sign-out": func(_ *testing.T, p *signInPanel, cookies []*http.Cookie) { p.get("/logout", cookies) },
		"the age limit": func(t *testing.T, _ *signInPanel, _ []*http.Cookie) {
			var row model.AdminSession
			database.GetDB().First(&row)
			if left := time.Until(time.UnixMilli(row.ExpiresAt)); left < 59*time.Minute || left > time.Hour {
				t.Fatalf("the sign-in lasts %s, want the hour the cookie has", left)
			}
			database.GetDB().Model(&row).Update("expires_at", time.Now().UnixMilli())
		},
		"a password change": func(_ *testing.T, p *signInPanel, _ []*http.Cookie) {
			database.GetDB().Model(&p.user).Update("login_epoch", 5)
		},
		"signing in again in that browser": func(_ *testing.T, p *signInPanel, cookies []*http.Cookie) {
			p.get("/login", cookies)
		},
		"the account going": func(_ *testing.T, p *signInPanel, _ []*http.Cookie) {
			database.GetDB().Delete(&p.user)
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			p := newSignInPanel(t)
			cookies := p.get("/login", nil).Result().Cookies()
			if got := p.get("/me", cookies).Body.String(); got != "seller" {
				t.Fatalf("signed in as %q", got)
			}
			end(t, p, cookies)
			if got := p.get("/me", cookies).Body.String(); got != "" {
				t.Fatalf("the copied cookie still signs in as %q", got)
			}
		})
	}
}

// A second browser of the same account goes on when the first signs out.
func TestSigningOutLeavesOtherBrowsersAlone(t *testing.T) {
	p := newSignInPanel(t)
	first, second := p.get("/login", nil).Result().Cookies(), p.get("/login", nil).Result().Cookies()
	p.get("/logout", first)
	if got := p.get("/me", second).Body.String(); got != "seller" {
		t.Fatalf("the other browser is signed in as %q", got)
	}
}

// A cookie of the version before carries an account and no ticket: it signs in again.
func TestACookieWithoutATicketIsNoSignIn(t *testing.T) {
	p := newSignInPanel(t)
	p.router.GET("/old", func(c *gin.Context) {
		s := sessions.Default(c)
		s.Set(loginUserKey, p.user.Id)
		s.Set(loginEpochKey, p.user.LoginEpoch)
		_ = s.Save()
	})
	if got := p.get("/me", p.get("/old", nil).Result().Cookies()).Body.String(); got != "" {
		t.Fatalf("a cookie without a ticket signs in as %q", got)
	}
}

// Behind a TLS proxy the panel itself speaks plain http, and a cookie without Secure would go out
// on the first plain request to the domain. Only a trusted proxy is believed about it.
func TestTheCookieIsSecureWhenTheBrowserCameOverHTTPS(t *testing.T) {
	p := newSignInPanel(t)
	forwarded := func(from string) func(*http.Request) {
		return func(r *http.Request) {
			r.RemoteAddr = from
			r.Header.Set("X-Forwarded-Proto", "https")
		}
	}
	cases := []struct {
		name string
		from func(*http.Request)
		want bool
	}{
		{"https here", func(r *http.Request) { r.TLS = &tls.ConnectionState{} }, true},
		{"https at the trusted proxy", forwarded("127.0.0.1:4000"), true},
		{"plain http", func(*http.Request) {}, false},
		{"a stranger claiming https", forwarded("203.0.113.7:4000"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, path := range []string{"/csrf", "/login", "/logout"} {
				for _, c := range p.get(path, nil, tc.from).Result().Cookies() {
					if c.Secure != tc.want {
						t.Errorf("%s sets Secure=%v, want %v", path, c.Secure, tc.want)
					}
				}
			}
		})
	}
}

// Anyone can fetch an anonymous session with its CSRF token and plant that cookie in a
// browser from a sibling host; the token must not survive the login it was planted for.
func TestSetLoginUserReplacesThePreLoginCSRFToken(t *testing.T) {
	p := newSignInPanel(t)
	first := p.get("/csrf", nil)
	planted := first.Body.String()
	signedIn := p.get("/login", first.Result().Cookies())
	afterLogin := p.get("/csrf", signedIn.Result().Cookies()).Body.String()
	if planted == "" || afterLogin == "" || afterLogin == planted {
		t.Fatalf("CSRF token before login %q, after login %q; want a fresh token", planted, afterLogin)
	}
}

// An open socket outlives its request: a sign-out or a new password must end it too.
func TestLoginOfAnOpenSocketEndsWithTheSignIn(t *testing.T) {
	p := newSignInPanel(t)
	var login Login
	p.router.GET("/socket", func(c *gin.Context) { login = CurrentLogin(c) })
	cookies := p.get("/login", nil).Result().Cookies()
	p.get("/socket", cookies)
	if user := login.User(); user == nil || user.Username != "seller" {
		t.Fatalf("a running sign-in gives %+v", user)
	}
	p.get("/logout", cookies)
	if user := login.User(); user != nil {
		t.Fatal("the socket goes on after the sign-out")
	}
}
