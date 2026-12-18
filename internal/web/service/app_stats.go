package service

import (
	"errors"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/util/common"

	"gorm.io/gorm"
)

const (
	maxAppMirrors = 5
	// A batch is what an app gathered since its last send; it sends at most every few minutes.
	maxAppStatsBatch       = 100
	appStatsBatchesPerHour = 30
	keptAppConnEvents      = 300_000
	appConnEventsMaxAge    = 14 * 24 * time.Hour
	maxAppStatsHours       = 24 * 14
)

var (
	ErrAppStatsOff     = errors.New("the panel does not take connection results")
	ErrAppTooManyStats = errors.New("this subscription sent too many connection results this hour")
	appStatsProtocol   = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	appStatsError      = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)
	appStatsNetworks   = []string{"wifi", "ethernet", "cellular", "other"}
	appStatsSystems    = []string{"windows", "macos", "linux", "android", "ios"}
)

// ParseAppMirrors reads the setting's subscription link prefixes, one a line, each ending in a slash.
func ParseAppMirrors(raw string) []string {
	out := []string{}
	for _, line := range strings.FieldsFunc(raw, func(r rune) bool { return r == '\n' || r == '\r' || r == ',' }) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasSuffix(line, "/") {
			line += "/"
		}
		if !slices.Contains(out, line) {
			out = append(out, line)
		}
		if len(out) == maxAppMirrors {
			break
		}
	}
	return out
}

// SanitizeAppMirrors checks every prefix is an http(s) address and writes them back one a line.
func SanitizeAppMirrors(raw string) (string, error) {
	mirrors := ParseAppMirrors(raw)
	for i, mirror := range mirrors {
		clean, err := SanitizeHTTPURL(mirror)
		if err != nil {
			return "", common.NewError("an app backup address is not an http(s) address:", mirror)
		}
		mirrors[i] = clean
	}
	return strings.Join(mirrors, "\n"), nil
}

// AppConnEventInput is one connect attempt as the app reports it.
type AppConnEventInput struct {
	At         int64  `json:"at"`
	Protocol   string `json:"protocol"`
	LocationID *int   `json:"locationId"`
	OK         bool   `json:"ok"`
	Ms         int    `json:"ms"`
	Error      string `json:"error"`
	Network    string `json:"network"`
	Carrier    string `json:"carrier"`
	OS         string `json:"os"`
	AppVersion string `json:"appVersion"`
}

// AppConnStat sums the attempts of one location, protocol and network over a period.
type AppConnStat struct {
	LocationID  int     `json:"locationId" example:"1"`
	Location    string  `json:"location" example:"Germany"`
	CountryCode string  `json:"countryCode" example:"DE"`
	Protocol    string  `json:"protocol" example:"vless"`
	Network     string  `json:"network" example:"cellular"`
	Carrier     string  `json:"carrier" example:"MCI"`
	Attempts    int64   `json:"attempts" example:"120"`
	Successes   int64   `json:"successes" example:"103"`
	SuccessRate float64 `json:"successRate" example:"85.8"`
	AvgMs       int     `json:"avgMs" example:"1840"`
	TopError    string  `json:"topError" example:"no_traffic"`
	LastAt      int64   `json:"lastAt" example:"1767225600000"`
}

// appStatsLimiter counts the batches of each subscription in the current hour; the events
// themselves are stored without it, so the limit lives in memory.
type appStatsLimiter struct {
	mu      sync.Mutex
	hour    int64
	batches map[string]int
}

var statsLimiter = &appStatsLimiter{batches: map[string]int{}}

func (l *appStatsLimiter) allow(subID string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if hour := now.Unix() / 3600; hour != l.hour {
		l.hour = hour
		l.batches = map[string]int{}
	}
	if l.batches[subID] >= appStatsBatchesPerHour {
		return false
	}
	l.batches[subID]++
	return true
}

func cleanConnEvent(in AppConnEventInput, now time.Time) (model.AppConnEvent, bool) {
	protocol := strings.ToLower(strings.TrimSpace(in.Protocol))
	if !appStatsProtocol.MatchString(protocol) {
		return model.AppConnEvent{}, false
	}
	at := in.At
	if at < now.Add(-48*time.Hour).UnixMilli() || at > now.Add(5*time.Minute).UnixMilli() {
		at = now.UnixMilli()
	}
	event := model.AppConnEvent{At: at, Protocol: protocol, OK: in.OK, Carrier: cutRunes(in.Carrier, 48)}
	if in.LocationID != nil && *in.LocationID > 0 {
		event.LocationID = *in.LocationID
	}
	if in.OK {
		event.Ms = min(max(in.Ms, 0), 120_000)
	} else if appStatsError.MatchString(in.Error) {
		event.Error = in.Error
	}
	if slices.Contains(appStatsNetworks, in.Network) {
		event.Network = in.Network
	}
	if slices.Contains(appStatsSystems, in.OS) {
		event.OS = in.OS
	}
	event.AppVersion = cutRunes(in.AppVersion, 24)
	return event, true
}

// RecordConnEvents stores a batch of connect results without the session's account or device,
// within the subscription's hourly limit, and drops what is past the age and size caps.
func (s *AppService) RecordConnEvents(session model.AppSession, batch []AppConnEventInput) (int, error) {
	enabled, err := s.settingService.GetAppStats()
	if err != nil {
		return 0, err
	}
	if !enabled {
		return 0, ErrAppStatsOff
	}
	now := time.Now()
	if !statsLimiter.allow(session.SubID, now) {
		return 0, ErrAppTooManyStats
	}
	events := make([]model.AppConnEvent, 0, min(len(batch), maxAppStatsBatch))
	for _, in := range batch[:min(len(batch), maxAppStatsBatch)] {
		if event, ok := cleanConnEvent(in, now); ok {
			events = append(events, event)
		}
	}
	if len(events) == 0 {
		return 0, nil
	}
	err = database.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&events).Error; err != nil {
			return err
		}
		return pruneConnEvents(tx, now.Add(-appConnEventsMaxAge).UnixMilli(), keptAppConnEvents)
	})
	return len(events), err
}

func pruneConnEvents(tx *gorm.DB, before int64, keep int) error {
	if err := tx.Where("at < ?", before).Delete(&model.AppConnEvent{}).Error; err != nil {
		return err
	}
	var newest model.AppConnEvent
	if err := tx.Select("id").Order("id DESC").Limit(1).Find(&newest).Error; err != nil {
		return err
	}
	if newest.Id > keep {
		return tx.Where("id <= ?", newest.Id-keep).Delete(&model.AppConnEvent{}).Error
	}
	return nil
}

type connStatKey struct {
	locationID                 int
	protocol, network, carrier string
}

type connStatSum struct {
	LocationID int
	Protocol   string
	Network    string
	Carrier    string
	Attempts   int64
	Successes  int64
	OkMs       int64
	LastAt     int64
}

type connStatFailure struct {
	LocationID int
	Protocol   string
	Network    string
	Carrier    string
	Error      string
	Count      int64
}

// ConnStats sums the attempts of the last hours per location, protocol, network and carrier,
// the worst success rate first.
func (s *AppService) ConnStats(hours int) ([]AppConnStat, error) {
	hours = min(max(hours, 1), maxAppStatsHours)
	since := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	db := database.GetDB()
	var sums []connStatSum
	err := db.Model(&model.AppConnEvent{}).
		Select("location_id, protocol, network, carrier, COUNT(*) AS attempts, "+
			"SUM(CASE WHEN ok THEN 1 ELSE 0 END) AS successes, SUM(CASE WHEN ok THEN ms ELSE 0 END) AS ok_ms, MAX(at) AS last_at").
		Where("at >= ?", since).
		Group("location_id, protocol, network, carrier").
		Scan(&sums).Error
	if err != nil {
		return nil, err
	}
	var failures []connStatFailure
	err = db.Model(&model.AppConnEvent{}).
		Select("location_id, protocol, network, carrier, error, COUNT(*) AS count").
		Where("at >= ? AND ok = ? AND error <> ''", since, false).
		Group("location_id, protocol, network, carrier, error").
		Scan(&failures).Error
	if err != nil {
		return nil, err
	}
	type topFailure struct {
		name  string
		count int64
	}
	topError := map[connStatKey]topFailure{}
	for _, f := range failures {
		key := connStatKey{f.LocationID, f.Protocol, f.Network, f.Carrier}
		if best := topError[key]; f.Count > best.count || (f.Count == best.count && f.Error < best.name) {
			topError[key] = topFailure{f.Error, f.Count}
		}
	}
	locations, err := s.Locations()
	if err != nil {
		return nil, err
	}
	byID := make(map[int]model.AppLocation, len(locations))
	for _, loc := range locations {
		byID[loc.Id] = loc
	}
	out := make([]AppConnStat, 0, len(sums))
	for _, sum := range sums {
		stat := AppConnStat{
			LocationID: sum.LocationID, Protocol: sum.Protocol, Network: sum.Network, Carrier: sum.Carrier,
			Attempts: sum.Attempts, Successes: sum.Successes, LastAt: sum.LastAt,
			TopError: topError[connStatKey{sum.LocationID, sum.Protocol, sum.Network, sum.Carrier}].name,
		}
		if loc, ok := byID[sum.LocationID]; ok {
			stat.Location, stat.CountryCode = loc.Name, loc.CountryCode
		}
		if sum.Attempts > 0 {
			stat.SuccessRate = float64(sum.Successes*1000/sum.Attempts) / 10
		}
		if sum.Successes > 0 {
			stat.AvgMs = int(sum.OkMs / sum.Successes)
		}
		out = append(out, stat)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SuccessRate != out[j].SuccessRate {
			return out[i].SuccessRate < out[j].SuccessRate
		}
		return out[i].Attempts > out[j].Attempts
	})
	return out, nil
}
