package web

import (
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service"
	"github.com/mhsanaei/3x-ui/v3/internal/web/service/panel"
)

// guideVideoForm is a multipart form of one MP4 of size bytes, written as it is read; pause waits
// between its 64 KiB pieces.
func guideVideoForm(size int64, pause time.Duration) (io.ReadCloser, string) {
	body, out := io.Pipe()
	form := multipart.NewWriter(out)
	go func() {
		part, err := form.CreateFormFile("file", "help.mp4")
		if err == nil {
			_, err = part.Write([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'm', 'p', '4', '2'})
		}
		chunk := make([]byte, 64<<10)
		for left := size - 12; err == nil && left > 0; left -= int64(len(chunk)) {
			time.Sleep(pause)
			_, err = part.Write(chunk[:min(int64(len(chunk)), left)])
		}
		if err == nil {
			err = form.Close()
		}
		out.CloseWithError(err)
	}()
	return body, form.FormDataContentType()
}

// uploadGuideVideo posts an MP4 of size bytes through the whole panel engine, written as it is sent,
// and returns the answer and the bytes the panel allocated meanwhile.
func uploadGuideVideo(t *testing.T, f *accessFixture, token string, size int64) (apiReply, uint64) {
	t.Helper()
	body, contentType := guideVideoForm(size, 0)
	req := httptest.NewRequest(http.MethodPost, "/panel/api/subGuide/media/upload", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	rec := httptest.NewRecorder()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f.engine.ServeHTTP(rec, req)
	runtime.ReadMemStats(&after)
	_ = body.Close()
	var reply apiReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("answer %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return reply, after.TotalAlloc - before.TotalAlloc
}

// H1: a guide video above the panel's 10 MiB body cap is held to the guide's own size setting only,
// and goes to disk as it arrives instead of into memory.
func TestAGuideVideoLargerThanTenMiBIsHeldToTheGuidesOwnLimit(t *testing.T) {
	f := newAccessFixture(t)
	token := f.token(t, "owner", panel.TokenAccess{UserId: f.owner.Id})
	const size = 24 << 20

	reply, allocated := uploadGuideVideo(t, f, token, size)
	if !reply.Success {
		t.Fatalf("a %d MiB video under the default 100 MB setting: %s", size>>20, reply.Msg)
	}
	var media model.SubGuideMedia
	if err := json.Unmarshal(reply.Obj, &media); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(service.GuideMediaDir() + "/" + media.Name)
	if err != nil || info.Size() != size || media.Size != size {
		t.Fatalf("stored %+v, file %v %v", media, info, err)
	}
	if allocated > 8<<20 {
		t.Fatalf("the panel allocated %d MiB for a %d MiB upload: it was held in memory", allocated>>20, size>>20)
	}

	if err := database.GetDB().Create(&model.Setting{Key: "subGuideMaxUploadMB", Value: "20"}).Error; err != nil {
		t.Fatal(err)
	}
	if refused, _ := uploadGuideVideo(t, f, token, size); refused.Success {
		t.Fatalf("a %d MiB video past the 20 MB setting was kept", size>>20)
	}
	entries, err := os.ReadDir(service.GuideMediaDir())
	if err != nil || len(entries) != 1 {
		t.Fatalf("files in the guide folder: %v %v", entries, err)
	}
}

// A video that takes longer to send than the panel's read and write timeouts still arrives while its
// bytes keep coming: those timeouts are for ordinary requests, not for an upload of 100 MB.
func TestASlowGuideUploadOutlastsThePanelsRequestTimeouts(t *testing.T) {
	f := newAccessFixture(t)
	token := f.token(t, "owner", panel.TokenAccess{UserId: f.owner.Id})
	timeout := panelRequestTimeout
	panelRequestTimeout = 500 * time.Millisecond
	t.Cleanup(func() { panelRequestTimeout = timeout })
	srv := newPanelHTTPServer(f.engine)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	body, contentType := guideVideoForm(12<<20, 8*time.Millisecond)
	req, err := http.NewRequest(http.MethodPost, "http://"+ln.Addr().String()+"/panel/api/subGuide/media/upload", body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", contentType)
	started := time.Now()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("after %v: %v", time.Since(started), err)
	}
	defer res.Body.Close()
	var reply apiReply
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil || !reply.Success {
		t.Fatalf("a 12 MiB upload over %v: %+v %v", time.Since(started), reply, err)
	}
	if took := time.Since(started); took < 3*panelRequestTimeout {
		t.Fatalf("the upload took only %v: it proves nothing about the timeouts", took)
	}
}
