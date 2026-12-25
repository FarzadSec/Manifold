package sub

import (
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mhsanaei/3x-ui/v3/internal/web/clientip"
)

const (
	// Drawing a page's QR codes takes up to half a second of a CPU. One address opens pageBurst pages
	// at once and one more each second, which everyone behind a mobile operator's address together
	// stays below: a page is opened by hand, and apps never ask for one.
	pageBurst, pagesPerSecond = 120, 1
	pageVisitorsKept          = 10_000
)

type pageVisitor struct {
	left float64
	at   time.Time
}

// pageLimiter holds each address to its share of the pages that cost CPU to draw.
type pageLimiter struct {
	mu       sync.Mutex
	visitors map[string]pageVisitor
}

// take uses up one page of an address's share; false when nothing is left of it.
func (l *pageLimiter) take(address string, now time.Time) bool {
	key, bounded := pageVisitorKey(address)
	if !bounded {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.visitors == nil {
		l.visitors = map[string]pageVisitor{}
	}
	v, known := l.visitors[key]
	if !known {
		l.makeRoomLocked(now)
		v = pageVisitor{left: pageBurst, at: now}
	}
	v.left = min(pageBurst, v.left+now.Sub(v.at).Seconds()*pagesPerSecond)
	v.at = now
	allowed := v.left >= 1
	if allowed {
		v.left--
	}
	l.visitors[key] = v
	return allowed
}

// makeRoomLocked forgets the visitors whose share is whole again, and any when that is not enough.
func (l *pageLimiter) makeRoomLocked(now time.Time) {
	if len(l.visitors) < pageVisitorsKept {
		return
	}
	for key, v := range l.visitors {
		if now.Sub(v.at) >= pageBurst/pagesPerSecond*time.Second {
			delete(l.visitors, key)
		}
	}
	for key := range l.visitors {
		if len(l.visitors) < pageVisitorsKept {
			return
		}
		delete(l.visitors, key)
	}
}

// pageVisitorKey is the address, or the /64 one visitor has of IPv6. An inner address is a relay's or
// a proxy's that names nobody, and stands for everyone behind it.
func pageVisitorKey(address string) (key string, bounded bool) {
	addr, err := netip.ParseAddr(address)
	if err != nil || addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return "", false
	}
	if addr.Is6() {
		prefix, _ := addr.WithZone("").Prefix(64)
		return prefix.String(), true
	}
	return addr.String(), true
}

// drawsPage reports whether the visitor may have another page drawn, and answers when not.
func (a *SUBController) drawsPage(c *gin.Context) bool {
	if a.pages.take(clientip.Of(c), time.Now()) {
		return true
	}
	c.Header("Retry-After", "1")
	c.String(http.StatusTooManyRequests, "Too many requests")
	return false
}
