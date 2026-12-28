package settings

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSSOAppSecretPriority(t *testing.T) {
	const cfg = `database: {dsn: local}
analyticsDb: {dsn: local}
clickhouse: {dsn: local}
auth:
  mode: sso
  sso:
    appSecret: "test: yaml # only"
`
	f := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(f, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYTICS_AUTH_MODE", "sso")
	const key = "ANALYTICS_SSO_APP_SECRET"
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		c, err := Load(f)
		if err != nil {
			t.Fatal(err)
		}
		if c.Auth.SSO.AppSecret != want {
			t.Fatal("unexpected SSO secret source")
		}
	}
	check("test: yaml # only")
	t.Setenv(key, "test-env")
	check("test-env")
	t.Setenv(key, "")
	check("test: yaml # only")
	t.Setenv(key, "   ")
	check("test: yaml # only")
}

func TestSSOConfig(t *testing.T) {
	const cfg = `database: {dsn: local}
analyticsDb: {dsn: local}
clickhouse: {dsn: local}
auth:
  mode: sso
  sso:
    idleTimeout: 90m
    requestTimeout: 3s
`
	f := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(f, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYTICS_AUTH_MODE", "sso")
	t.Setenv("ANALYTICS_SSO_APP_SECRET", "")
	if _, err := Load(f); err == nil {
		t.Fatal("missing secret must not fall back to HMAC")
	}
	t.Setenv("ANALYTICS_SSO_APP_SECRET", "fake-test-secret")
	t.Setenv("ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS", "9, 12")
	t.Setenv("ANALYTICS_SSO_LOGIN_URL", "https://sso.szjtnet.com/enter?state={STATE}")
	c, err := Load(f)
	if err != nil {
		t.Fatal(err)
	}
	s := c.Auth.SSO
	if s.AppSecret != "fake-test-secret" {
		t.Fatal("SSO environment secret not applied")
	}
	if s.IdleTimeout != 90*time.Minute || s.RequestTimeout != 3*time.Second || s.Expire != 12*time.Hour || len(s.BootstrapAdminIDs) != 2 {
		t.Fatal("SSO overrides not applied")
	}
	for _, u := range []string{"http://sso.szjtnet.com", "https://other.invalid/"} {
		s.LoginURL = u
		if err = s.validate(); err == nil {
			t.Fatal("unsafe login URL accepted")
		}
	}
	t.Setenv("ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS", "0")
	if _, err = Load(f); err == nil {
		t.Fatal("zero admin ID accepted")
	}
}
