package sub

import (
	"archive/zip"
	"bytes"
	"mime"
	"net/http"
	"path"
	"strings"
	"testing"
)

// androidMimeExt is Android's MimeTypeMap for the types these routes may send.
var androidMimeExt = map[string]string{"text/plain": "txt", "application/zip": "zip", "text/html": "html"}

// androidSavedName is the name Android's MediaStore gives a download (MediaProvider's
// splitFileName): an extension its type does not map back to gets the type's own appended.
func androidSavedName(contentType, name string) string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	ext := strings.TrimPrefix(path.Ext(name), ".")
	typeExt, known := androidMimeExt[mediaType]
	if !known || mediaType == "application/octet-stream" || typeExt == ext {
		return name
	}
	return name + "." + typeExt
}

func attachmentName(t *testing.T, disposition string) string {
	t.Helper()
	kind, params, err := mime.ParseMediaType(disposition)
	if err != nil || kind != "attachment" || params["filename"] == "" {
		t.Fatalf("Content-Disposition %q is no attachment with a name", disposition)
	}
	return params["filename"]
}

// Every file a customer downloads must land under the name it was given: a WireGuard
// config sent as text/plain saves as Netherlands.conf.txt on Android, which no app opens.
func TestDownloadsKeepTheirNameAndExtensionOnAndroid(t *testing.T) {
	seedFilesAccount(t)
	router := newFilesRouter()
	for _, tc := range []struct{ path, name string }{
		{"/subs/" + filesSubID + "/wireguard/1", "Netherlands.conf"},
		{"/subs/" + filesSubID + "/wireguard/all.zip", "wireguard.zip"},
		{"/subs/" + filesSubID + "/openvpn/1", "Netherlands.ovpn"},
		{"/subs/" + filesSubID + "/openvpn/all.zip", "openvpn.zip"},
		{"/subs/" + filesSubID + "/v2ray/all.txt", filesUser + "-v2ray.txt"},
	} {
		rec := getFiles(t, router, tc.path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s = %d", tc.path, rec.Code)
		}
		name := attachmentName(t, rec.Header().Get("Content-Disposition"))
		if name != tc.name {
			t.Fatalf("%s is named %q, want %q", tc.path, name, tc.name)
		}
		if saved := androidSavedName(rec.Header().Get("Content-Type"), name); saved != tc.name {
			t.Fatalf("%s (%s) saves on Android as %q", tc.path, rec.Header().Get("Content-Type"), saved)
		}
		if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%s may be sniffed into another type", tc.path)
		}
	}
}

// Download all on the OpenVPN tab is one archive of every location's profile, named as each file is.
func TestOpenVPNDownloadAllIsOneArchiveOfEveryProfile(t *testing.T) {
	seedFilesAccount(t)
	router := newFilesRouter()
	rec := getFiles(t, router, "/subs/"+filesSubID+"/openvpn/all.zip", "")
	zr, err := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len()))
	if err != nil {
		t.Fatalf("archive: %v (%d)", err, rec.Code)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, ","); got != "Netherlands.ovpn,Germany.ovpn,Germany-2.ovpn,Backup.ovpn" {
		t.Fatalf("archive holds %s", got)
	}
}

// Download all on the V2Ray tab holds the links a proxy app imports, one per line, and nothing
// a proxy app cannot run.
func TestV2RayDownloadAllHoldsOnlyTheProxyLinks(t *testing.T) {
	seedFilesAccount(t)
	router := newFilesRouter()
	body := getFiles(t, router, "/subs/"+filesSubID+"/v2ray/all.txt", "").Body.String()
	lines := strings.Split(strings.TrimSpace(body), "\n")
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "vless://") {
		t.Fatalf("v2ray file = %q, want the one vless link", body)
	}
	if rec := getFiles(t, router, "/subs/unknown/v2ray/all.txt", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown subscription = %d, want 404", rec.Code)
	}
}

// L2TP has no file an app opens; download all on its tab keeps what a customer types into the
// device's VPN settings, as text that saves as .txt everywhere.
func TestL2TPDownloadAllHoldsEachAccountsSettings(t *testing.T) {
	seedSubDB(t)
	seedNativeAccount(t, "native-sub")
	rec := getFiles(t, newFilesRouter(), "/subs/native-sub/l2tp/all.txt", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("l2tp file = %d", rec.Code)
	}
	name := attachmentName(t, rec.Header().Get("Content-Disposition"))
	if name != "dana-l2tp.txt" || androidSavedName(rec.Header().Get("Content-Type"), name) != name {
		t.Fatalf("l2tp file is %q as %s", name, rec.Header().Get("Content-Type"))
	}
	want := "l2tp-dana\nType: L2TP/IPsec PSK\nServer: vpn.example.com\nUsername: dana\nPassword: dana-pass-1\nPre-shared key (PSK): shared-key-123\n"
	if rec.Body.String() != want {
		t.Fatalf("l2tp file =\n%s\nwant\n%s", rec.Body.String(), want)
	}
}
