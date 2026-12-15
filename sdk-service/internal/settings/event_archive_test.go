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

func TestValidateEventArchiveClusterURLs(t *testing.T) {
	cases := []struct {
		name string
		url  string
		ok   bool
	}{
		{"single", "nats://user:pass@nats1:4222", true},
		{"three seeds", "nats://user:pass@nats1:4222,nats://user:pass@nats2:4222,nats://user:pass@nats3:4222", true},
		{"tls seeds", "tls://nats1:4222,tls://nats2:4222", true},
		{"escaped comma in credential", "nats://user:p%2Cass@nats1:4222,nats://user:p%2Cass@nats2:4222", true},
		{"empty seed", "nats://nats1:4222,,nats://nats2:4222", false},
		{"trailing comma", "nats://nats1:4222,", false},
		{"leading comma", ",nats://nats1:4222", false},
		{"invalid second scheme", "nats://nats1:4222,http://nats2:4222", false},
		{"missing second host", "nats://nats1:4222,nats://", false},
		{"space in list", "nats://nats1:4222, nats://nats2:4222", false},
		{"path", "nats://nats1:4222,nats://nats2:4222/path", false},
		{"query", "nats://nats1:4222,nats://nats2:4222?x=y", false},
		{"fragment", "nats://nats1:4222,nats://nats2:4222#x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validArchiveConfig()
			cfg.Enabled = true
			cfg.Replicas = 3
			cfg.URL = tc.url
			err := ValidateArchiveConfig(cfg)
			if (err == nil) != tc.ok {
				t.Fatalf("validation error = %v, want valid = %v", err, tc.ok)
			}
		})
	}
}
