package app

import (
	"context"

	"testing"
	"time"

	"xzitpocket-control/internal/store/sqlite"
)

func TestObserveLoginAttemptCreatesRiskEvent(t *testing.T) {
	a, store := newCatalogApp(t)
	ctx := context.Background()
	cfg := a.cfg()
	cfg.RiskLoginWindow = time.Minute
	cfg.RiskLoginCount = 2
	cfg.RiskDeviceCount = 1
	a.SetConfigForTesting(cfg)
	device := sqlite.Device{ID: "dev-risk", DeviceSerial: "s", Installation: "i", TokenHash: "h", PublicKey: "k", Platform: "android", AppVersion: "1", CreatedAt: time.Now().UTC(), LastSeenAt: time.Now().UTC()}
	if err := store.CreateDevice(ctx, device); err != nil {
		t.Fatal(err)
	}
	a.ObserveLoginAttempt(ctx, device.ID, "source-hash", "malformed_request")
	a.ObserveLoginAttempt(ctx, device.ID, "", "malformed_request")
	events, _, err := store.ListRiskEvents(ctx, 10, 0, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != "login_attempt_burst" || events[0].ObservedCount < 2 {
		t.Fatalf("risk events = %+v", events)
	}
	// A closed store only logs.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	a.ObserveLoginAttempt(ctx, device.ID, "source-hash", "malformed_request")
}
