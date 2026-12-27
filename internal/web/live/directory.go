package live

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// directoryFor is how long the names are kept: a new user's speed may show this much later.
const directoryFor = 10 * time.Second

type account struct {
	email string
	owner int
}

// directory maps what engines and nodes call things to the panel's inbounds and accounts.
type directory struct {
	inbounds []model.Inbound
	nodes    map[int]bool
	byTag    map[int]map[string]int
	accounts map[string]account
}

func newDirectory(inbounds []model.Inbound, clients []model.ClientRecord) *directory {
	d := &directory{
		inbounds: inbounds, nodes: map[int]bool{}, byTag: map[int]map[string]int{},
		accounts: make(map[string]account, len(clients)),
	}
	for _, in := range inbounds {
		node := 0
		if in.NodeID != nil {
			node = *in.NodeID
			d.nodes[node] = true
		}
		tags := d.byTag[node]
		if tags == nil {
			tags = map[string]int{}
			d.byTag[node] = tags
		}
		tags[in.Tag] = in.Id
	}
	// Under the stored name, and under the lower-case one an engine may report where that names
	// one user only: two that differ in letter case alone may have two owners.
	folded := map[string]int{}
	for _, c := range clients {
		folded[strings.ToLower(c.Email)]++
	}
	for _, c := range clients {
		a := account{email: c.Email, owner: c.OwnerId}
		if lower := strings.ToLower(c.Email); folded[lower] == 1 {
			d.accounts[lower] = a
		}
		d.accounts[c.Email] = a
	}
	return d
}

// inboundOn finds the inbound a node calls tag, 0 for none. The panel prefixes the tag of a node's
// inbound with the node, and either side may hold the shorter form.
func (d *directory) inboundOn(node int, tag string) int {
	tags := d.byTag[node]
	if id := tags[tag]; id != 0 || node == 0 {
		return id
	}
	prefix := "n" + strconv.Itoa(node) + "-"
	if short, ok := strings.CutPrefix(tag, prefix); ok {
		return tags[short]
	}
	return tags[prefix+tag]
}

func (d *directory) account(email string) (account, bool) {
	a, ok := d.accounts[email]
	if !ok {
		a, ok = d.accounts[strings.ToLower(email)]
	}
	return a, ok
}

// directoryCache holds the names of the database it read; a restored one has others.
var directoryCache struct {
	sync.Mutex
	at  time.Time
	db  *gorm.DB
	dir *directory
}

func loadDirectory() (*directory, error) {
	directoryCache.Lock()
	defer directoryCache.Unlock()
	db := database.GetDB()
	if directoryCache.dir != nil && directoryCache.db == db && time.Since(directoryCache.at) < directoryFor {
		return directoryCache.dir, nil
	}
	var inbounds []model.Inbound
	if err := db.Model(&model.Inbound{}).Select("id", "tag", "remark", "protocol", "node_id").Order("id ASC").Find(&inbounds).Error; err != nil {
		return nil, err
	}
	var clients []model.ClientRecord
	if err := db.Model(&model.ClientRecord{}).Select("email", "owner_id").Find(&clients).Error; err != nil {
		return nil, err
	}
	directoryCache.dir, directoryCache.db, directoryCache.at = newDirectory(inbounds, clients), db, time.Now()
	return directoryCache.dir, nil
}
