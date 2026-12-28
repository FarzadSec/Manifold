package service

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mhsanaei/3x-ui/v3/internal/util/netsafe"
)

// P6-04: the panel's own direct requests went out with no dial guard, so a URL an account could
// set (the theme catalogue) read the status of any service on this server's network.
func TestPanelRequestsReachOnlyPublicAddresses(t *testing.T) {
	setupBulkDB(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer srv.Close()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&SettingService{}).NewProxiedHTTPClient(5 * time.Second).Do(req)
	if err == nil {
		resp.Body.Close()
	}
	if !errors.Is(err, netsafe.ErrPrivateAddressBlocked) || hits.Load() != 0 {
		t.Fatalf("a loopback service was reached: err %v, %d requests", err, hits.Load())
	}
}

// The S3 endpoint is the backup admin's own choice and often a store on the same network
// (MinIO beside the panel): guarding the panel's requests must not cut it off.
func TestS3BackupTargetOnThisNetworkStaysReachable(t *testing.T) {
	setupBulkDB(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`<ListBucketResult><IsTruncated>false</IsTruncated></ListBucketResult>`))
	}))
	defer srv.Close()
	svc := &BackupService{}
	target, err := svc.Save(BackupTargetInput{
		Name: "minio", Enable: true, Kind: "s3", Endpoint: srv.URL, Bucket: "b", AccessKey: "a", SecretKey: strPtr("s"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Files(target.Id); err != nil || hits.Load() == 0 {
		t.Fatalf("the S3 store on this network: err %v, %d requests", err, hits.Load())
	}
}
