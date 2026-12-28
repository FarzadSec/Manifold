package subguide

import (
	"errors"
	"strings"
	"testing"
)

// The page is useful before an admin edits anything: every tab and platform has its own steps in
// both languages, and every default passes the checks an admin's own blocks must pass.
func TestEveryTabAndPlatformHasAValidDefaultInBothLanguages(t *testing.T) {
	for _, tab := range Tabs {
		for _, platform := range Platforms {
			for _, lang := range Langs {
				blocks := Default(tab, platform, lang)
				if len(blocks) == 0 {
					t.Fatalf("%s/%s/%s has no default guide", tab, platform, lang)
				}
				if err := Validate(blocks); err != nil {
					t.Fatalf("%s/%s/%s default: %v", tab, platform, lang, err)
				}
				for _, b := range blocks {
					if b.Type == TypeVideo || b.Media != "" {
						t.Fatalf("%s/%s/%s: a default may not hold a video or an upload", tab, platform, lang)
					}
					if lang == "fa" && b.Type == TypeSteps && !hasPersian(strings.Join(b.Items, "")) {
						t.Fatalf("%s/%s/fa steps are not in Persian: %q", tab, platform, b.Items)
					}
				}
			}
		}
	}
	if Default("v2ray", "beos", "fa") != nil || Default("ssh", "android", "fa") != nil {
		t.Fatalf("an unknown tab or platform has a default")
	}
}

func hasPersian(s string) bool {
	for _, r := range s {
		if r >= 0x0600 && r <= 0x06FF {
			return true
		}
	}
	return false
}

// An admin's blocks reach every customer's page, so only known, bounded shapes with http(s) links
// and the panel's own uploads get through.
func TestValidateRefusesWhatThePageCannotShowSafely(t *testing.T) {
	long := strings.Repeat("ب", MaxTextRunes+1)
	for _, tc := range []struct {
		name  string
		block GuideBlock
		field string
	}{
		{"unknown type", GuideBlock{Type: "html", Text: "<b>x</b>"}, "type"},
		{"empty paragraph", GuideBlock{Type: TypeParagraph, Text: "  "}, "text"},
		{"long paragraph", GuideBlock{Type: TypeParagraph, Text: long}, "text"},
		{"control character", GuideBlock{Type: TypeParagraph, Text: "hi\x1b[31m"}, "text"},
		{"heading over two lines", GuideBlock{Type: TypeHeading, Text: "a\nb"}, "text"},
		{"callout tone", GuideBlock{Type: TypeCallout, Tone: "danger", Text: "x"}, "tone"},
		{"no steps", GuideBlock{Type: TypeSteps}, "items"},
		{"empty step", GuideBlock{Type: TypeSteps, Items: []string{"one", ""}}, "items"},
		{"javascript button", GuideBlock{Type: TypeButton, Label: "x", URL: "javascript:alert(1)"}, "url"},
		{"javascript with a host", GuideBlock{Type: TypeButton, Label: "x", URL: "javascript://example.com/%0Aalert(1)"}, "url"},
		{"data image", GuideBlock{Type: TypeImage, URL: "data:image/png;base64,AAAA"}, "url"},
		{"button without host", GuideBlock{Type: TypeButton, Label: "x", URL: "https:///path"}, "url"},
		{"button with a login", GuideBlock{Type: TypeButton, Label: "x", URL: "https://user:pass@example.com/"}, "url"},
		{"video with both", GuideBlock{Type: TypeVideo, URL: "https://example.com/a.mp4", Media: "0123456789abcdef0123456789abcdef.mp4"}, "media"},
		{"video with neither", GuideBlock{Type: TypeVideo}, "media"},
		{"upload outside the folder", GuideBlock{Type: TypeVideo, Media: "../../etc/passwd"}, "media"},
		{"image upload that is a video", GuideBlock{Type: TypeImage, Media: "0123456789abcdef0123456789abcdef.mp4"}, "media"},
		{"stray field", GuideBlock{Type: TypeHeading, Text: "x", URL: "https://example.com"}, "url"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate([]GuideBlock{{Type: TypeHeading, Text: "ok"}, tc.block})
			var bad *BlockError
			if !errors.As(err, &bad) || bad.Index != 1 || bad.Field != tc.field {
				t.Fatalf("Validate = %v, want a %q error on block 1", err, tc.field)
			}
		})
	}
	ok := []GuideBlock{
		{Type: TypeHeading, Text: "نصب برنامه"},
		{Type: TypeParagraph, Text: "خط اول\nخط دوم با **WireGuard**"},
		{Type: TypeCallout, Tone: ToneWarning, Text: "VPN را خاموش کنید"},
		{Type: TypeSteps, Items: []string{"یک", "دو"}},
		{Type: TypeButton, Label: "دانلود", URL: "https://github.com/2dust/v2rayNG/releases/latest"},
		{Type: TypeVideo, Media: "0123456789abcdef0123456789abcdef.webm", Text: "ویدیو"},
		{Type: TypeVideo, URL: "https://example.com/guide.mp4"},
		{Type: TypeImage, Media: "0123456789abcdef0123456789abcdef.png", Text: "تصویر"},
	}
	if err := Validate(ok); err != nil {
		t.Fatalf("Validate(good blocks) = %v", err)
	}
	if err := Validate(make([]GuideBlock, MaxBlocks+1)); !errors.Is(err, ErrTooManyBlocks) {
		t.Fatalf("Validate(%d blocks) = %v", MaxBlocks+1, err)
	}
}
