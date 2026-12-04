package settings

import "testing"

func validArchiveConfig() EventArchive {
	return EventArchive{
		Stream: "SDK_EVENT_ARCHIVE", Subject: "sdk.event.archive",
		MaxAge: "0s", MaxBytes: 5 * 1024 * 1024 * 1024,
		MaxMessages: 10_000_000, Replicas: 1,
		ConnectTimeout: "2s", PublishTimeout: "500ms",
	}
}

func TestValidateEventArchiveDefaultsAndEnabledURL(t *testing.T) {
	cfg := validArchiveConfig()
	if err := validateEventArchive(cfg); err != nil {
		t.Fatalf("disabled archive defaults should be valid: %v", err)
	}
	cfg.Enabled = true
	if err := validateEventArchive(cfg); err == nil {
		t.Fatal("enabled archive without URL was accepted")
	}
	cfg.URL = "nats://archive-user:archive-password@nats.internal:4222"
	if err := validateEventArchive(cfg); err != nil {
		t.Fatalf("valid NATS URL rejected: %v", err)
	}
}

func TestValidateEventArchiveRejectsUnsafeSettings(t *testing.T) {
	cases := []struct {
		name string
		edit func(*EventArchive)
	}{
		{"wildcard subject", func(c *EventArchive) { c.Subject = "sdk.>" }},
		{"expiring messages", func(c *EventArchive) { c.MaxAge = "1h" }},
		{"no byte limit", func(c *EventArchive) { c.MaxBytes = 0 }},
		{"invalid replica count", func(c *EventArchive) { c.Replicas = 2 }},
		{"unsupported URL scheme", func(c *EventArchive) { c.Enabled = true; c.URL = "http://nats.internal:4222" }},
		{"missing host", func(c *EventArchive) { c.Enabled = true; c.URL = "nats://" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validArchiveConfig()
			tc.edit(&cfg)
			if err := validateEventArchive(cfg); err == nil {
				t.Fatal("invalid archive configuration was accepted")
			}
		})
	}
}
