package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/livespeed"
)

// ErrNoLiveSpeeds is returned for a node whose panel is too old to report live speeds.
var ErrNoLiveSpeeds = errors.New("the node's panel does not report live speeds")

// FetchLiveSpeeds reads what every inbound and user of the node moves right now. The node samples
// only while it is asked.
func (r *Remote) FetchLiveSpeeds(ctx context.Context) (*livespeed.LiveReport, error) {
	env, err := r.do(ctx, http.MethodGet, "panel/api/server/speeds", nil)
	if err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 403") {
			return nil, fmt.Errorf("%w: %w", ErrNoLiveSpeeds, err)
		}
		return nil, err
	}
	var report livespeed.LiveReport
	if err := json.Unmarshal(env.Obj, &report); err != nil {
		return nil, fmt.Errorf("decode live speeds: %w", err)
	}
	if len(report.Inbounds) > maxNodeInbounds || len(report.Users) > maxNodeMapValues {
		return nil, errRemoteResponseTooLarge
	}
	return &report, nil
}
