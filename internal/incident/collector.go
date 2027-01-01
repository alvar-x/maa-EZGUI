package incident

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"
	"github.com/maa-ezgui/maa-ezgui/internal/domain"
	"github.com/maa-ezgui/maa-ezgui/internal/store"
)

// Collector captures 3-layer black-box evidence (MAA logs + Android logcat + failure screenshot)
// BEFORE Redroid restarts or shuts down, and persists the Incident record in SQLite.
type Collector struct {
	pending           chan struct{}
	store             *store.Store
	device            domain.DeviceAdapter
	pub               domain.EventPublisher
	allowLocalWebhook bool // test-only bypass for httptest loopback servers
}

func NewCollector(st *store.Store, dev domain.DeviceAdapter, pub domain.EventPublisher) *Collector {
	return &Collector{pending: make(chan struct{}, 4), store: st, device: dev, pub: pub}
}

func (c *Collector) Collect(ctx context.Context, req domain.IncidentCollectRequest) (*domain.Incident, error) {
	incID := "inc-" + uuid.NewString()
	now := time.Now().UTC().UnixMilli()

	var evidenceDir string
	if req.AttemptDir != "" {
		evidenceDir = filepath.Join(req.AttemptDir, "evidence", incID)
		_ = os.MkdirAll(evidenceDir, 0o750)
	}

	meta := map[string]any{
		"incidentId": incID,
		"attemptId":  req.AttemptID,
		"runId":      req.RunID,
		"category":   req.Category,
		"severity":   req.Severity,
		"summary":    req.Summary,
		"capturedAt": now,
		"artifacts":  map[string]string{},
	}
	artifacts := meta["artifacts"].(map[string]string)

	// Capture Android logcat & failure screenshot with short independent timeouts so failure never blocks incident creation.
	if c.device != nil && evidenceDir != "" {
		logcatPath := filepath.Join(evidenceDir, "logcat.txt")
		lcCtx, cancelLC := context.WithTimeout(ctx, 4*time.Second)
		if err := c.device.CaptureLogcat(lcCtx, logcatPath, 500); err == nil {
			artifacts["logcat"] = "logcat.txt"
		}
		cancelLC()

		shotPath := filepath.Join(evidenceDir, "failure.png")
		shCtx, cancelSH := context.WithTimeout(ctx, 4*time.Second)
		if err := c.device.CaptureScreenshot(shCtx, shotPath); err == nil {
			artifacts["screenshot"] = "failure.png"
		}
		cancelSH()
	}

	// Evidence may exhaust the caller's deadline. Respect explicit shutdown.
	if ctx.Err() == context.Canceled {
		return nil, ctx.Err()
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if evidenceDir != "" {
		if b, err := json.MarshalIndent(meta, "", "  "); err == nil {
			_ = os.WriteFile(filepath.Join(evidenceDir, "meta.json"), b, 0o640)
		}
	}

	severity := req.Severity
	if severity == "" {
		severity = "error"
	}
	inc := domain.Incident{
		ID:           incID,
		AttemptID:    req.AttemptID,
		UpdateID:     req.UpdateID,
		Category:     req.Category,
		Severity:     severity,
		Summary:      req.Summary,
		EvidencePath: evidenceDir,
		CreatedAt:    now,
	}
	if err := c.store.InsertIncident(saveCtx, inc); err != nil {
		return nil, err
	}
	if c.pub != nil {
		c.pub.Publish("incident.created", inc)
	}
	c.notify(inc, req.AttemptDir)
	return &inc, nil
}
