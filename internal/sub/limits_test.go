package sub

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/seats"
)

func TestBodiesOfTheAppAreBounded(t *testing.T) {
	seedAppAccount(t, true)
	t.Cleanup(func() { seats.Local().TakeDepartures() })
	if err := database.GetDB().Model(&model.Setting{}).Where("key = ?", "subPath").Update("value", "/sub/").Error; err != nil {
		t.Fatal(err)
	}
	router, err := (&Server{}).initRouter()
	if err != nil {
		t.Fatal(err)
	}
	router.POST("/probe"+appReportPath, countBody)
	router.POST("/probe", countBody)
	token := loginApp(t, router, "/sub/")
	call := func(path string, size int) (int, map[string]any) {
		return callApp(t, router, appCall{method: http.MethodPost, path: "/sub/" + appSubID + path, token: token, hwid: appDevice, body: map[string]any{
			"protocol": "wireguard", "message": "it does not connect", "log": strings.Repeat("a", size),
		}})
	}
	if code, _ := call("/app/v1/disconnected", 100); code != http.StatusOK {
		t.Errorf("a small goodbye = %d", code)
	}
	if code, body := call("/app/v1/disconnected", 8<<10); code != http.StatusBadRequest || body["error"] != "bad_request" {
		t.Errorf("a goodbye of 8 KB = %d %v", code, body)
	}
	if code, _ := call(appReportPath, 1<<20); code != http.StatusOK {
		t.Errorf("a report with a log of 1 MB = %d", code)
	}

	read := func(path string) int {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://vpn.example.com"+path, strings.NewReader(strings.Repeat("a", 1<<20))))
		n, _ := strconv.Atoi(w.Body.String())
		return n
	}
	if n := read("/probe"); n != appStatsBodyLimit {
		t.Errorf("a route that sets no bound read %d bytes", n)
	}
	if n := read("/probe" + appReportPath); n != 1<<20 {
		t.Errorf("a report was cut at %d bytes", n)
	}
}

func countBody(c *gin.Context) {
	n, _ := io.Copy(io.Discard, c.Request.Body)
	c.String(http.StatusOK, strconv.FormatInt(n, 10))
}

func TestPagesAreBoundedByAddress(t *testing.T) {
	seedAppAccount(t, true)
	oldDistFS := distFS
	distFS = testDistFS
	t.Cleanup(func() { distFS = oldDistFS })
	router := newAppTestRouter()
	get := func(path, from string) int {
		req := httptest.NewRequest(http.MethodGet, "http://vpn.example.com/sub/"+appSubID+path, nil)
		req.RemoteAddr = from
		req.Header.Set("X-HWID", appDevice)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w.Code
	}
	const visitor, relay = "203.0.113.7:4000", "127.0.0.1:4000"
	for i := range pageBurst {
		if code := get("/wireguard", visitor); code != http.StatusOK {
			t.Fatalf("page %d = %d", i, code)
		}
	}
	for _, path := range []string{"/wireguard", "/openvpn", "?html=1"} {
		if code := get(path, visitor); code != http.StatusTooManyRequests {
			t.Errorf("%s past the bound = %d", path, code)
		}
		if code := get(path, relay); code == http.StatusTooManyRequests {
			t.Errorf("%s from the machine itself is bounded", path)
		}
		if code := get(path, "203.0.113.8:4000"); code == http.StatusTooManyRequests {
			t.Errorf("%s from another address is refused with it", path)
		}
	}
	if code := get("", visitor); code != http.StatusOK {
		t.Errorf("an app's request for the subscription = %d", code)
	}
}

func TestPageShareComesBack(t *testing.T) {
	var l pageLimiter
	now := time.Unix(1_800_000_000, 0)
	opened := func(address string, tries int) (n int) {
		for range tries {
			if l.take(address, now) {
				n++
			}
		}
		return n
	}
	if n := opened("2a01:4f8:1:1::7", 2*pageBurst); n != pageBurst {
		t.Fatalf("%d pages at once", n)
	}
	// One visitor has a whole /64 to take addresses from.
	if n := opened("2a01:4f8:1:1:ffff::9", 5); n != 0 {
		t.Fatalf("%d more from the same line", n)
	}
	now = now.Add(10 * time.Second)
	if n := opened("2a01:4f8:1:1::7", 50); n != 10*pagesPerSecond {
		t.Fatalf("%d pages ten seconds later", n)
	}
	for i := range pageVisitorsKept + 50 {
		opened("198."+strconv.Itoa(20+i>>16)+"."+strconv.Itoa(i>>8&255)+"."+strconv.Itoa(i&255), 1)
	}
	if n := len(l.visitors); n > pageVisitorsKept {
		t.Fatalf("%d visitors are kept", n)
	}
}
