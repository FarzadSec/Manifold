package service

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

// Each of several new devices found the last slot free before any had taken it. SQLite locks a
// writing transaction from its start and never showed it.
func TestNewDevicesAtOnceKeepToTheLimitOnPostgres(t *testing.T) {
	db := durablePostgresDB(t)
	StartTrafficWriter()
	t.Cleanup(StopTrafficWriter)
	svc := &ClientService{}
	for round := range 5 {
		subID := fmt.Sprintf("race-%d-%d", time.Now().UnixNano(), round)
		record := &model.ClientRecord{Email: subID + "@x", SubID: subID, Enable: true, LimitHwid: 1}
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			db.Where("sub_id = ?", subID).Delete(&model.ClientHwid{})
			db.Delete(record)
		})
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range 8 {
			wg.Go(func() {
				<-start
				if _, err := svc.EnforceHwidForSubID(subID, HwidRequest{Hwid: fmt.Sprint("device-", i)}); err != nil {
					t.Error(err)
				}
			})
		}
		close(start)
		wg.Wait()
		var registered int64
		if err := db.Model(&model.ClientHwid{}).Where("sub_id = ?", subID).Count(&registered).Error; err != nil {
			t.Fatal(err)
		}
		if registered != 1 {
			t.Fatalf("round %d: %d devices registered under a limit of 1", round, registered)
		}
	}
}
