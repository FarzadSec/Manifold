package locale

import (
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

type fixedLang string

func (l fixedLang) GetTgLang() (string, error) { return string(l), nil }

// The Telegram bot re-runs InitLocalizer while the panel serves requests; a request must
// never read the bundle while it is being filled (a concurrent map access kills the process).
func TestInitLocalizerWhileServingRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	translations := fstest.MapFS{"translation/en_US.json": {Data: []byte(`{"hello": "Hello"}`)}}
	engine := gin.New()
	engine.Use(LocalizerMiddleware())
	engine.GET("/", func(c *gin.Context) { c.String(http.StatusOK, I18nForLang("en-US", "hello")) })

	var wg sync.WaitGroup
	wg.Go(func() {
		for range 200 {
			if err := InitLocalizer(translations, fixedLang("en-US")); err != nil {
				t.Errorf("InitLocalizer: %v", err)
				return
			}
		}
	})
	for range 4 {
		wg.Go(func() {
			for range 200 {
				engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
			}
		})
	}
	wg.Wait()
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Body.String() != "Hello" {
		t.Fatalf("after re-initialisation the bundle answers %q, want Hello", rec.Body.String())
	}
}

// go-i18n takes a group that holds a key such as "one" or "other" for plural forms, and a panel with
// one in its translation files does not start.
func TestTheRealTranslationsLoad(t *testing.T) {
	if err := InitLocalizer(os.DirFS(".."), fixedLang("en-US")); err != nil {
		t.Fatal(err)
	}
	if got := I18nForLang("fa-IR", "pages.tunnels.upgrade.move"); got != "انتقال" {
		t.Fatalf("a Persian string reads as %q", got)
	}
}
