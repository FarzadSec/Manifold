package controller

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func guideRouter(t *testing.T) *gin.Engine {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewSubGuideController(router.Group("/panel/api/subGuide"))
	return router
}

func uploadGuideFile(t *testing.T, router *gin.Engine, name string, body []byte) map[string]any {
	t.Helper()
	var form bytes.Buffer
	w := multipart.NewWriter(&form)
	part, err := w.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	part.Write(body)
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/panel/api/subGuide/media/upload", &form)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return responseObj(t, rec.Body.String())
}

// A video the admin uploads plays in the editor: its type is its own, and a player's range request
// gets the asked bytes; a file over the size setting is refused before it is kept.
func TestAGuideVideoUploadsAndPlaysWithRanges(t *testing.T) {
	router := guideRouter(t)
	if err := database.GetDB().Create(&model.Setting{Key: "subGuideMaxUploadMB", Value: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	video := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'}, bytes.Repeat([]byte("v"), 4000)...)
	saved := uploadGuideFile(t, router, "help.mp4", video)
	obj, _ := saved["obj"].(map[string]any)
	name, _ := obj["name"].(string)
	if saved["success"] != true || !strings.HasSuffix(name, ".mp4") {
		t.Fatalf("upload = %v", saved)
	}

	req := httptest.NewRequest(http.MethodGet, "/panel/api/subGuide/media/"+name, nil)
	req.Header.Set("Range", "bytes=4-11")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "ftypmp42" || rec.Header().Get("Content-Range") != "bytes 4-11/4012" {
		t.Fatalf("range = %d %q %q", rec.Code, rec.Header().Get("Content-Range"), rec.Body.String())
	}
	if rec.Header().Get("Content-Type") != "video/mp4" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers = %v", rec.Header())
	}

	big := append(append([]byte{}, video[:12]...), bytes.Repeat([]byte("v"), 2<<20)...)
	if refused := uploadGuideFile(t, router, "big.mp4", big); refused["success"] != false {
		t.Fatalf("an upload past the 1 MB setting was kept: %v", refused)
	}
	var count int64
	database.GetDB().Model(&model.SubGuideMedia{}).Count(&count)
	if count != 1 {
		t.Fatalf("uploads stored = %d, want 1", count)
	}
}
