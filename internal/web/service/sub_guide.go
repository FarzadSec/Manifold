package service

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm/clause"

	"github.com/mhsanaei/3x-ui/v3/internal/config"
	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/logger"
	"github.com/mhsanaei/3x-ui/v3/internal/subguide"
)

var (
	ErrGuideSection       = errors.New("no such guide section")
	ErrGuideMediaMissing  = errors.New("the guide names an upload that does not exist")
	ErrGuideMediaType     = errors.New("only MP4 or WebM videos and PNG, JPEG or WebP pictures can be uploaded")
	ErrGuideMediaTooLarge = errors.New("the upload is larger than the guide's size limit")
	ErrGuideMediaNotFound = errors.New("no such upload")
)

const maxGuideMediaTitle = 120

// GuideSection is one tab, platform and language of the connection guide; Custom is set when the
// admin saved it, otherwise Blocks are the shipped default.
type GuideSection struct {
	Tab      string                `json:"tab" example:"wireguard"`
	Platform string                `json:"platform" example:"android"`
	Lang     string                `json:"lang" example:"fa"`
	Blocks   []subguide.GuideBlock `json:"blocks"`
	Custom   bool                  `json:"custom" example:"false"`
}

// SubGuideService stores the subscription page's connection guide and its uploads.
type SubGuideService struct{}

// GuideMediaDir is where uploads are kept, beside the database.
func GuideMediaDir() string { return filepath.Join(config.GetDBFolderPath(), "sub-guide") }

func (s *SubGuideService) stored() (map[[3]string][]subguide.GuideBlock, error) {
	var rows []model.SubGuideSection
	if err := database.GetDB().Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[[3]string][]subguide.GuideBlock, len(rows))
	for _, row := range rows {
		var blocks []subguide.GuideBlock
		if err := json.Unmarshal([]byte(row.Blocks), &blocks); err != nil {
			logger.Warningf("guide section %s/%s/%s is unreadable, showing the default: %v", row.Tab, row.Platform, row.Lang, err)
			continue
		}
		out[[3]string{row.Tab, row.Platform, row.Lang}] = blocks
	}
	return out, nil
}

// Sections is every section of the guide as the page shows it.
func (s *SubGuideService) Sections() ([]GuideSection, error) {
	stored, err := s.stored()
	if err != nil {
		return nil, err
	}
	out := make([]GuideSection, 0, len(subguide.Tabs)*len(subguide.Platforms)*len(subguide.Langs))
	for _, tab := range subguide.Tabs {
		for _, platform := range subguide.Platforms {
			for _, lang := range subguide.Langs {
				section := GuideSection{Tab: tab, Platform: platform, Lang: lang}
				section.Blocks, section.Custom = stored[[3]string{tab, platform, lang}]
				if !section.Custom {
					section.Blocks = subguide.Default(tab, platform, lang)
				}
				out = append(out, section)
			}
		}
	}
	return out, nil
}

// Save replaces one section with the admin's blocks once they pass every check.
func (s *SubGuideService) Save(tab, platform, lang string, blocks []subguide.GuideBlock) error {
	if !subguide.ValidKey(tab, platform, lang) {
		return ErrGuideSection
	}
	if blocks == nil {
		blocks = []subguide.GuideBlock{}
	}
	if err := subguide.Validate(blocks); err != nil {
		return err
	}
	for _, b := range blocks {
		if b.Media == "" {
			continue
		}
		var count int64
		if err := database.GetDB().Model(&model.SubGuideMedia{}).Where("name = ?", b.Media).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return ErrGuideMediaMissing
		}
	}
	body, err := json.Marshal(blocks)
	if err != nil {
		return err
	}
	row := model.SubGuideSection{Tab: tab, Platform: platform, Lang: lang, Blocks: string(body)}
	return database.GetDB().Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tab"}, {Name: "platform"}, {Name: "lang"}},
		DoUpdates: clause.AssignmentColumns([]string{"blocks", "updated_at"}),
	}).Create(&row).Error
}

// Reset puts the shipped default back for one section.
func (s *SubGuideService) Reset(tab, platform, lang string) error {
	if !subguide.ValidKey(tab, platform, lang) {
		return ErrGuideSection
	}
	return database.GetDB().Where("tab = ? AND platform = ? AND lang = ?", tab, platform, lang).Delete(&model.SubGuideSection{}).Error
}

// GuidePage is the guide of a subscription page: tab, then platform, then language.
type GuidePage map[string]map[string]map[string][]subguide.GuideBlock

// ForPage is the guide of the given tabs, every platform and language, without blocks whose
// upload was deleted since.
func (s *SubGuideService) ForPage(tabs []string) GuidePage {
	stored, err := s.stored()
	if err != nil {
		logger.Warning("guide sections:", err)
	}
	var names []string
	database.GetDB().Model(&model.SubGuideMedia{}).Pluck("name", &names)
	uploaded := make(map[string]bool, len(names))
	for _, n := range names {
		uploaded[n] = true
	}
	page := GuidePage{}
	for _, tab := range tabs {
		for _, platform := range subguide.Platforms {
			for _, lang := range subguide.Langs {
				blocks, custom := stored[[3]string{tab, platform, lang}]
				if !custom {
					blocks = subguide.Default(tab, platform, lang)
				}
				if blocks == nil {
					continue
				}
				kept := make([]subguide.GuideBlock, 0, len(blocks))
				for _, b := range blocks {
					if b.Media == "" || uploaded[b.Media] {
						kept = append(kept, b)
					}
				}
				if page[tab] == nil {
					page[tab] = map[string]map[string][]subguide.GuideBlock{}
				}
				if page[tab][platform] == nil {
					page[tab][platform] = map[string][]subguide.GuideBlock{}
				}
				page[tab][platform][lang] = kept
			}
		}
	}
	return page
}

// Media lists the uploads, newest first.
func (s *SubGuideService) Media() ([]model.SubGuideMedia, error) {
	media := []model.SubGuideMedia{}
	err := database.GetDB().Order("id DESC").Find(&media).Error
	return media, err
}

var guideMediaTypes = map[string]string{
	".mp4": "video/mp4", ".webm": "video/webm", ".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp",
}

// sniffGuideMedia names the extension of a file by its first bytes, never by the name it came with.
func sniffGuideMedia(head []byte) string {
	switch {
	case len(head) >= 12 && string(head[4:8]) == "ftyp":
		return ".mp4"
	case bytes.HasPrefix(head, []byte{0x1a, 0x45, 0xdf, 0xa3}) && bytes.Contains(head[:min(len(head), 64)], []byte("webm")):
		return ".webm"
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return ".png"
	case bytes.HasPrefix(head, []byte{0xff, 0xd8, 0xff}):
		return ".jpg"
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return ".webp"
	}
	return ""
}

func guideMediaTitle(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	for utf8.RuneCountInString(name) > maxGuideMediaTitle {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if strings.TrimSpace(name) == "" || name == "." || name == "/" {
		return "upload"
	}
	return name
}

// SaveMedia stores an upload of at most maxBytes under a random name of its sniffed type.
func (s *SubGuideService) SaveMedia(r io.Reader, title string, maxBytes int64) (model.SubGuideMedia, error) {
	head := make([]byte, 64)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return model.SubGuideMedia{}, ErrGuideMediaType
	}
	head = head[:n]
	ext := sniffGuideMedia(head)
	if ext == "" {
		return model.SubGuideMedia{}, ErrGuideMediaType
	}
	dir := GuideMediaDir()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return model.SubGuideMedia{}, err
	}
	tmp, err := os.CreateTemp(dir, ".upload-*")
	if err != nil {
		return model.SubGuideMedia{}, err
	}
	defer os.Remove(tmp.Name())
	written, copyErr := io.Copy(tmp, io.LimitReader(io.MultiReader(bytes.NewReader(head), r), maxBytes+1))
	if closeErr := tmp.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		return model.SubGuideMedia{}, copyErr
	}
	if written > maxBytes {
		return model.SubGuideMedia{}, ErrGuideMediaTooLarge
	}
	random := make([]byte, 16)
	if _, err := rand.Read(random); err != nil {
		return model.SubGuideMedia{}, err
	}
	media := model.SubGuideMedia{Name: hex.EncodeToString(random) + ext, Title: guideMediaTitle(title), Size: written}
	media.Kind = subguide.MediaKind(media.Name)
	if err := os.Rename(tmp.Name(), filepath.Join(dir, media.Name)); err != nil {
		return model.SubGuideMedia{}, err
	}
	if err := database.GetDB().Create(&media).Error; err != nil {
		_ = os.Remove(filepath.Join(dir, media.Name))
		return model.SubGuideMedia{}, err
	}
	return media, nil
}

// MediaFile is the path and type of a stored upload; ok is false for any other name.
func (s *SubGuideService) MediaFile(name string) (path, mimeType string, ok bool) {
	if !subguide.MediaName.MatchString(name) {
		return "", "", false
	}
	var media model.SubGuideMedia
	if err := database.GetDB().Where("name = ?", name).First(&media).Error; err != nil {
		return "", "", false
	}
	path = filepath.Join(GuideMediaDir(), name)
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	return path, guideMediaTypes[filepath.Ext(name)], true
}

// ServeMedia answers with an upload as its own type only, ranges included, and 404 otherwise.
func (s *SubGuideService) ServeMedia(w http.ResponseWriter, r *http.Request, name string) {
	path, mimeType, ok := s.MediaFile(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", mimeType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", "inline")
	h.Set("Cache-Control", "private, max-age=604800, immutable")
	h.Del("Pragma")
	h.Del("Expires")
	http.ServeContent(w, r, "", info.ModTime(), f)
}

// DeleteMedia removes an upload; a guide block that shows it is left out of the page from then on.
func (s *SubGuideService) DeleteMedia(name string) error {
	if !subguide.MediaName.MatchString(name) {
		return ErrGuideMediaNotFound
	}
	res := database.GetDB().Where("name = ?", name).Delete(&model.SubGuideMedia{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrGuideMediaNotFound
	}
	if err := os.Remove(filepath.Join(GuideMediaDir(), name)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove %s: %w", name, err)
	}
	return nil
}
