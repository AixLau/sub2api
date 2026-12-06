package securityaudit

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

type captureCountingJobRepository struct {
	fakeJobRepository
	captures      atomic.Int32
	snapshot      PromptSnapshot
	configVersion int64
	maxRecords    int
}

func (r *captureCountingJobRepository) RecordCapture(_ context.Context, snapshot PromptSnapshot, configVersion int64, maxRecords int) (*Event, error) {
	r.snapshot, r.configVersion, r.maxRecords = snapshot, configVersion, maxRecords
	r.captures.Add(1)
	return nil, nil
}

// The request-path scope check must not drop selected-user captures: they are
// taken even while prompt auditing is off and regardless of the audit groups.
func TestPromptServiceEnqueueKeepsSelectedUserCaptureOutsideAuditScope(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		selector CaptureUser
	}{
		{name: "audit off, selected by ID", selector: CaptureUser{UserID: 9}},
		{name: "async audit, group out of scope, selected by email", enabled: true, selector: CaptureUser{Email: "selected@example.com"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := asyncConfig()
			cfg.Enabled = tc.enabled
			cfg.AllGroups = false
			cfg.GroupIDs = []int64{1}
			cfg.CaptureUsers = []CaptureUser{tc.selector}
			cfg.CaptureMaxRecords = 25
			repo := &captureCountingJobRepository{}
			svc := memoryTestPromptService(cfg, repo)
			groupID := int64(2)
			req := asyncRequest()
			req.GroupID = &groupID
			req.UserID = 9
			req.UserEmail = "Selected@example.com"
			req.UserAgent = "Go-http-client/2.0"

			require.NoError(t, svc.Enqueue(context.Background(), req))
			svc.enqueueWG.Wait()

			require.Equal(t, int32(1), repo.captures.Load())
			require.Equal(t, string(req.Body), repo.snapshot.FullRequestBody)
			require.Equal(t, cfg.ConfigVersion, repo.configVersion)
			require.Equal(t, cfg.CaptureMaxRecords, repo.maxRecords)
			require.Zero(t, repo.createdSnapshot.MessageCount)
		})
	}
}

func TestPromptServiceDoesNotCaptureUnselectedHTTPClient(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inScope bool
	}{
		{name: "in scope still queues normal audit", inScope: true},
		{name: "out of scope skips audit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := asyncConfig()
			cfg.AllGroups = tc.inScope
			cfg.CaptureUsers = []CaptureUser{{UserID: 9}}
			repo := &captureCountingJobRepository{}
			svc := memoryTestPromptService(cfg, repo)
			req := asyncRequest()
			req.UserID = 8
			req.UserAgent = "Go-http-client/2.0"

			require.NoError(t, svc.Enqueue(context.Background(), req))
			svc.enqueueWG.Wait()

			require.Zero(t, repo.captures.Load(), "unselected HTTP clients must not be retained verbatim")
			if tc.inScope {
				require.Positive(t, repo.createdSnapshot.MessageCount)
			} else {
				require.Zero(t, repo.createdSnapshot.MessageCount)
			}
		})
	}
}
