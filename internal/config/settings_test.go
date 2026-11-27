package config

import (
	"strings"
	"testing"
	"time"
)

func TestApplyRuntimeRoundTrip(t *testing.T) {
	source := Config{
		PublicBaseURL:        "https://con.example.com/",
		EventRetentionDays:   45,
		AuditRetentionDays:   7,
		OverviewScalePercent: 150,
		RiskLoginWindow:      3 * time.Minute,
		RiskLoginCount:       9,
		RiskDeviceCount:      4,
		COSRegion:            "ap-shanghai",
		COSBucket:            "assets",
		COSSecretID:          "id",
		COSSecretKey:         "key",
		COSWebsiteBucket:     "site",
		MonitorSecretID:      "mid",
		MonitorSecretKey:     "mkey",
	}
	var parsed Config
	if err := ApplyRuntime(&parsed, RuntimeValues(source)); err != nil {
		t.Fatal(err)
	}
	if parsed.PublicBaseURL != "https://con.example.com" {
		t.Fatalf("URL not normalized: %q", parsed.PublicBaseURL)
	}
	if parsed.EventRetentionDays != 45 || parsed.RiskLoginCount != 9 {
		t.Fatalf("numbers not applied: %+v", parsed)
	}
	if parsed.RiskLoginWindow != 3*time.Minute {
		t.Fatalf("risk window not applied: %v", parsed.RiskLoginWindow)
	}
	if parsed.COSSecretKey != source.COSSecretKey || parsed.MonitorSecretKey != source.MonitorSecretKey {
		t.Fatal("cloud credentials were not restored")
	}
}

func TestApplyRuntimeRejectsInvalid(t *testing.T) {
	for key, value := range map[string]string{
		SettingEventRetentionDays:   "0",
		SettingOverviewScalePercent: "-1",
		SettingRiskLoginWindow:      "soon",
	} {
		cfg := Config{}
		if err := ApplyRuntime(&cfg, map[string]string{key: value}); err == nil {
			t.Fatalf("ApplyRuntime accepted %s=%q", key, value)
		} else if !strings.Contains(err.Error(), key) {
			t.Fatalf("error for %s does not name the key: %v", key, err)
		}
	}
}
