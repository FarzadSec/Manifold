package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/subguide"
)

func initGuideTestDB(t *testing.T) *SubGuideService {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XUI_DB_FOLDER", dir)
	dbtest.InitDB(t, filepath.Join(dir, "x-ui.db"))
	return &SubGuideService{}
}

// mp4Head is the start of a real MP4 file: a box size, then "ftyp" and a brand.
var mp4Head = []byte{0, 0, 0, 0x20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 2, 0, 'i', 's', 'o', 'm', 'i', 's', 'o', '2'}

func sectionOf(t *testing.T, svc *SubGuideService, tab, platform, lang string) GuideSection {
	t.Helper()
	sections, err := svc.Sections()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sections {
		if s.Tab == tab && s.Platform == platform && s.Lang == lang {
			return s
		}
	}
	t.Fatalf("no section %s/%s/%s among %d", tab, platform, lang, len(sections))
	return GuideSection{}
}

// The editor saves one section, shows it as the admin's own and can put the shipped guide back.
func TestAGuideSectionIsSavedAndResetToTheDefault(t *testing.T) {
	svc := initGuideTestDB(t)
	if n, _ := svc.Sections(); len(n) != len(subguide.Tabs)*len(subguide.Platforms)*len(subguide.Langs) {
		t.Fatalf("sections = %d, want every tab, platform and language", len(n))
	}
	own := []subguide.GuideBlock{{Type: subguide.TypeHeading, Text: "راهنمای ما"}, {Type: subguide.TypeSteps, Items: []string{"یک", "دو"}}}
	if err := svc.Save("wireguard", "android", "fa", own); err != nil {
		t.Fatalf("Save = %v", err)
	}
	got := sectionOf(t, svc, "wireguard", "android", "fa")
	if !got.Custom || len(got.Blocks) != 2 || got.Blocks[1].Items[1] != "دو" {
		t.Fatalf("saved section = %+v", got)
	}
	if other := sectionOf(t, svc, "wireguard", "android", "en"); other.Custom {
		t.Fatalf("saving Persian changed the English section")
	}
	if err := svc.Reset("wireguard", "android", "fa"); err != nil {
		t.Fatalf("Reset = %v", err)
	}
	back := sectionOf(t, svc, "wireguard", "android", "fa")
	if back.Custom || len(back.Blocks) != len(subguide.Default("wireguard", "android", "fa")) {
		t.Fatalf("reset section = %+v, want the default", back)
	}
}

func TestSavingAGuideRefusesBadBlocksAndUnknownSections(t *testing.T) {
	svc := initGuideTestDB(t)
	err := svc.Save("openvpn", "ios", "fa", []subguide.GuideBlock{{Type: subguide.TypeButton, Label: "x", URL: "javascript://x.com/%0Aalert(1)"}})
	var bad *subguide.BlockError
	if !errors.As(err, &bad) || bad.Field != "url" {
		t.Fatalf("Save(bad link) = %v", err)
	}
	if err := svc.Save("ssh", "ios", "fa", nil); !errors.Is(err, ErrGuideSection) {
		t.Fatalf("Save(unknown tab) = %v", err)
	}
	if err := svc.Save("openvpn", "ios", "fa", []subguide.GuideBlock{{Type: subguide.TypeVideo, Media: strings.Repeat("a", 32) + ".mp4"}}); !errors.Is(err, ErrGuideMediaMissing) {
		t.Fatalf("Save(video of no upload) = %v", err)
	}
	if sectionOf(t, svc, "openvpn", "ios", "fa").Custom {
		t.Fatalf("a refused section was stored")
	}
}

// Only a real MP4/WebM video or PNG/JPEG/WebP picture is kept, under a random name of its sniffed
// type, and never past the size cap: whatever is stored is served to customers as that type.
func TestGuideUploadsKeepOnlyRealMediaUnderTheCap(t *testing.T) {
	svc := initGuideTestDB(t)
	video := append(append([]byte{}, mp4Head...), bytes.Repeat([]byte{7}, 2000)...)
	media, err := svc.SaveMedia(bytes.NewReader(video), "راهنمای اندروید.mov", 1<<20)
	if err != nil {
		t.Fatalf("SaveMedia(mp4) = %v", err)
	}
	if !subguide.MediaName.MatchString(media.Name) || !strings.HasSuffix(media.Name, ".mp4") || media.Kind != subguide.TypeVideo || media.Size != int64(len(video)) || media.Title != "راهنمای اندروید.mov" {
		t.Fatalf("stored media = %+v", media)
	}
	path, mimeType, ok := svc.MediaFile(media.Name)
	if !ok || mimeType != "video/mp4" {
		t.Fatalf("MediaFile = %q %q %v", path, mimeType, ok)
	}
	if body, err := os.ReadFile(path); err != nil || !bytes.Equal(body, video) {
		t.Fatalf("stored bytes differ: %v", err)
	}

	html := []byte("<html><script>alert(1)</script></html>" + strings.Repeat(" ", 100))
	if _, err := svc.SaveMedia(bytes.NewReader(html), "guide.mp4", 1<<20); !errors.Is(err, ErrGuideMediaType) {
		t.Fatalf("SaveMedia(html named .mp4) = %v", err)
	}
	if _, err := svc.SaveMedia(bytes.NewReader(video), "big.mp4", int64(len(video)-1)); !errors.Is(err, ErrGuideMediaTooLarge) {
		t.Fatalf("SaveMedia(over the cap) = %v", err)
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatalf("media folder holds %d files, want only the one kept", len(entries))
	}
	for _, name := range []string{"../x-ui.db", "..%2fx-ui.db", strings.Repeat("a", 32) + ".mp4", "x.mp4"} {
		if _, _, ok := svc.MediaFile(name); ok {
			t.Fatalf("MediaFile(%q) found a file", name)
		}
	}

	if err := svc.Save("wireguard", "ios", "fa", []subguide.GuideBlock{{Type: subguide.TypeVideo, Media: media.Name}}); err != nil {
		t.Fatalf("Save(video of an upload) = %v", err)
	}
	if err := svc.DeleteMedia(media.Name); err != nil {
		t.Fatalf("DeleteMedia = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("deleted upload is still on disk: %v", err)
	}
	page := svc.ForPage([]string{"wireguard"})
	for _, b := range page["wireguard"]["ios"]["fa"] {
		if b.Media != "" {
			t.Fatalf("the page still shows a deleted upload: %+v", b)
		}
	}
}

// The page carries only the tabs the account has, every platform in both languages.
func TestThePageGetsTheGuidesOfItsTabsOnly(t *testing.T) {
	svc := initGuideTestDB(t)
	own := []subguide.GuideBlock{{Type: subguide.TypeParagraph, Text: "متن ادمین"}}
	if err := svc.Save("openvpn", "windows", "fa", own); err != nil {
		t.Fatal(err)
	}
	page := svc.ForPage([]string{"openvpn", "l2tp"})
	if len(page) != 2 || page["wireguard"] != nil {
		t.Fatalf("page tabs = %d", len(page))
	}
	if got := page["openvpn"]["windows"]["fa"]; len(got) != 1 || got[0].Text != "متن ادمین" {
		t.Fatalf("the admin's section is not on the page: %+v", got)
	}
	if got := page["l2tp"]["ios"]["en"]; len(got) == 0 {
		t.Fatalf("a default section is missing from the page")
	}
}
