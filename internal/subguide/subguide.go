// Package subguide is the connection guide of the subscription page: per protocol tab and platform,
// in Persian and English, a list of blocks an admin arranges, with defaults shipped in the binary.
package subguide

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Tabs of the subscription page, one per kind of config an account can hold.
const (
	TabV2Ray     = "v2ray"
	TabWireGuard = "wireguard"
	TabOpenVPN   = "openvpn"
	TabL2TP      = "l2tp"
	TabApp       = "app"
	TabBrowser   = "browser"
)

var (
	Tabs      = []string{TabV2Ray, TabWireGuard, TabOpenVPN, TabL2TP, TabApp, TabBrowser}
	Platforms = []string{"android", "ios", "windows", "macos", "linux"}
	Langs     = []string{"fa", "en"}
)

// Block types and callout tones.
const (
	TypeHeading   = "heading"
	TypeParagraph = "paragraph"
	TypeCallout   = "callout"
	TypeSteps     = "steps"
	TypeButton    = "button"
	TypeVideo     = "video"
	TypeImage     = "image"

	ToneInfo    = "info"
	ToneWarning = "warning"
	ToneSuccess = "success"
)

// Limits of one section; the page carries every section of an account's tabs.
const (
	MaxBlocks       = 40
	MaxItems        = 20
	MaxTextRunes    = 2000
	MaxHeadingRunes = 120
	MaxLabelRunes   = 80
	MaxCaptionRunes = 200
	MaxURLLength    = 2048
)

// GuideBlock is one piece of a guide. Text is the body of a heading, paragraph or callout and the
// caption of a video or image; Media names an upload, URL a link outside the panel.
type GuideBlock struct {
	Type  string   `json:"type" example:"steps"`
	Text  string   `json:"text,omitempty" example:"برنامه را باز کنید"`
	Tone  string   `json:"tone,omitempty" example:"info"`
	Items []string `json:"items,omitempty" example:"[\"برنامه را نصب کنید\",\"روی اتصال بزنید\"]"`
	Label string   `json:"label,omitempty" example:"دانلود WireGuard"`
	URL   string   `json:"url,omitempty" example:"https://www.wireguard.com/install/"`
	Media string   `json:"media,omitempty" example:"0f1e2d3c4b5a69788796a5b4c3d2e1f0.mp4"`
}

// ErrTooManyBlocks is returned for a section past MaxBlocks.
var ErrTooManyBlocks = fmt.Errorf("a guide section holds at most %d blocks", MaxBlocks)

// BlockError says which block was refused and in which field.
type BlockError struct {
	Index  int
	Field  string
	Reason string
}

func (e *BlockError) Error() string {
	return fmt.Sprintf("block %d: %s: %s", e.Index+1, e.Field, e.Reason)
}

// MediaName is the name an upload is stored under: random, so it can be neither guessed nor
// steered outside the media folder.
var MediaName = regexp.MustCompile(`^[0-9a-f]{32}\.(mp4|webm|png|jpg|webp)$`)

// MediaKind tells a video upload from an image upload by its extension.
func MediaKind(name string) string {
	switch {
	case strings.HasSuffix(name, ".mp4"), strings.HasSuffix(name, ".webm"):
		return TypeVideo
	case MediaName.MatchString(name):
		return TypeImage
	}
	return ""
}

// ValidKey reports whether tab, platform and lang name a section.
func ValidKey(tab, platform, lang string) bool {
	return slices.Contains(Tabs, tab) && slices.Contains(Platforms, platform) && slices.Contains(Langs, lang)
}

// Validate checks a section's blocks; the page shows text as text, so the checks are on shape,
// size and links.
func Validate(blocks []GuideBlock) error {
	if len(blocks) > MaxBlocks {
		return ErrTooManyBlocks
	}
	for i, b := range blocks {
		if field, reason := checkBlock(b); field != "" {
			return &BlockError{Index: i, Field: field, Reason: reason}
		}
	}
	return nil
}

func checkBlock(b GuideBlock) (field, reason string) {
	allowed := map[string]bool{"type": true}
	switch b.Type {
	case TypeHeading:
		allowed["text"] = true
		if r := checkText(b.Text, MaxHeadingRunes, false, true); r != "" {
			return "text", r
		}
	case TypeParagraph:
		allowed["text"] = true
		if r := checkText(b.Text, MaxTextRunes, true, true); r != "" {
			return "text", r
		}
	case TypeCallout:
		allowed["text"], allowed["tone"] = true, true
		if !slices.Contains([]string{ToneInfo, ToneWarning, ToneSuccess}, b.Tone) {
			return "tone", "must be info, warning or success"
		}
		if r := checkText(b.Text, MaxTextRunes, true, true); r != "" {
			return "text", r
		}
	case TypeSteps:
		allowed["items"] = true
		if len(b.Items) == 0 || len(b.Items) > MaxItems {
			return "items", fmt.Sprintf("must hold 1 to %d steps", MaxItems)
		}
		for _, item := range b.Items {
			if r := checkText(item, MaxTextRunes, true, true); r != "" {
				return "items", r
			}
		}
	case TypeButton:
		allowed["label"], allowed["url"] = true, true
		if r := checkText(b.Label, MaxLabelRunes, false, true); r != "" {
			return "label", r
		}
		if r := checkURL(b.URL); r != "" {
			return "url", r
		}
	case TypeVideo, TypeImage:
		allowed["text"], allowed["url"], allowed["media"] = true, true, true
		if (b.URL == "") == (b.Media == "") {
			return "media", "give either an upload or a link"
		}
		if b.Media != "" && MediaKind(b.Media) != b.Type {
			return "media", "not an upload of this kind"
		}
		if b.URL != "" {
			if r := checkURL(b.URL); r != "" {
				return "url", r
			}
		}
		if r := checkText(b.Text, MaxCaptionRunes, false, false); r != "" {
			return "text", r
		}
	default:
		return "type", "unknown block type"
	}
	for name, set := range map[string]bool{
		"text": b.Text != "", "tone": b.Tone != "", "items": len(b.Items) > 0,
		"label": b.Label != "", "url": b.URL != "", "media": b.Media != "",
	} {
		if set && !allowed[name] {
			return name, "not used by a " + b.Type + " block"
		}
	}
	return "", ""
}

func checkText(s string, maxRunes int, multiline, required bool) string {
	if required && strings.TrimSpace(s) == "" {
		return "is empty"
	}
	if !utf8.ValidString(s) {
		return "is not valid UTF-8"
	}
	if utf8.RuneCountInString(s) > maxRunes {
		return fmt.Sprintf("is longer than %d characters", maxRunes)
	}
	for _, r := range s {
		if r == '\n' && multiline {
			continue
		}
		if unicode.IsControl(r) {
			return "holds a control character"
		}
	}
	return ""
}

func checkURL(raw string) string {
	if raw == "" {
		return "is empty"
	}
	if len(raw) > MaxURLLength {
		return fmt.Sprintf("is longer than %d characters", MaxURLLength)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return "must be an http or https link"
	}
	if u.User != nil {
		return "must not carry a login"
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "holds a space or control character"
		}
	}
	return ""
}

//go:embed defaults.json
var defaultsJSON []byte

var defaults = mustLoadDefaults()

func mustLoadDefaults() map[string]map[string]map[string][]GuideBlock {
	var out map[string]map[string]map[string][]GuideBlock
	if err := json.Unmarshal(defaultsJSON, &out); err != nil {
		panic(errors.Join(errors.New("subguide: defaults.json"), err))
	}
	return out
}

// Default is the shipped guide of a section, a fresh copy; nil for an unknown section.
func Default(tab, platform, lang string) []GuideBlock {
	if !ValidKey(tab, platform, lang) {
		return nil
	}
	return cloneBlocks(defaults[tab][platform][lang])
}

func cloneBlocks(in []GuideBlock) []GuideBlock {
	if in == nil {
		return nil
	}
	out := make([]GuideBlock, len(in))
	for i, b := range in {
		b.Items = slices.Clone(b.Items)
		out[i] = b
	}
	return out
}
