package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/web/entity"
	"github.com/mhsanaei/3x-ui/v3/internal/web/locale"
)

// A group that was saved answered "Could not save the group", which the page showed in green, and a tunnel refused for a
// taken port answered "Tunnel saved (port 443 is already used…)".
func TestASaveAnswersWithWhatBecameOfIt(t *testing.T) {
	gin.SetMode(gin.TestMode)
	type row struct{ ID int }
	ask := func(v *row, err error) entity.Msg {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
		c.Set("I18n", func(_ locale.I18nType, key string, _ ...string) string { return key })
		answerSave(c, v, err, "saved", "failed")
		var msg entity.Msg
		if err := json.Unmarshal(w.Body.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	taken := errors.New("port 443 is taken")
	for _, tc := range []struct {
		name string
		row  *row
		err  error
		ok   bool
		msg  string
	}{
		{"saved", &row{1}, nil, true, "saved"},
		{"refused", nil, taken, false, "failed (port 443 is taken)"},
		{"saved here, not on the relay", &row{1}, taken, false, "saved (port 443 is taken)"},
	} {
		if got := ask(tc.row, tc.err); got.Success != tc.ok || got.Msg != tc.msg {
			t.Errorf("%s: answered %v %q, want %v %q", tc.name, got.Success, got.Msg, tc.ok, tc.msg)
		}
	}
}
