package settings

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/bootstrap"
)

type SSO struct {
	BaseURL           string        `yaml:"baseUrl"`
	LoginURL          string        `yaml:"loginUrl"`
	AppCode           string        `yaml:"appCode"`
	AppSecret         string        `yaml:"appSecret" json:"-"`
	BootstrapAdminIDs []int64       `yaml:"bootstrapAdminIds"`
	RequestTimeout    time.Duration `yaml:"requestTimeout"`
	Expire            time.Duration `yaml:"expire"`
	IdleTimeout       time.Duration `yaml:"idleTimeout"`
}

func defaultSSO() SSO {
	return SSO{BaseURL: "https://sso.szjtnet.com", AppCode: "ops-analytics", RequestTimeout: 5 * time.Second, Expire: 12 * time.Hour, IdleTimeout: 2 * time.Hour}
}

func (s *SSO) applyEnv() error {
	bootstrap.OverrideString("ANALYTICS_SSO_APP_CODE", &s.AppCode)
	if secret := os.Getenv("ANALYTICS_SSO_APP_SECRET"); strings.TrimSpace(secret) != "" {
		s.AppSecret = secret
	}
	bootstrap.OverrideString("ANALYTICS_SSO_LOGIN_URL", &s.LoginURL)
	if raw, ok := os.LookupEnv("ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS"); ok {
		s.BootstrapAdminIDs = nil
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		for _, v := range strings.Split(raw, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil || id <= 0 {
				return errors.New("ANALYTICS_SSO_BOOTSTRAP_ADMIN_IDS 应为逗号分隔的正整数")
			}
			s.BootstrapAdminIDs = append(s.BootstrapAdminIDs, id)
		}
	}
	return nil
}

func (s SSO) validate() error {
	if strings.TrimSpace(s.AppCode) == "" {
		return errors.New("SSO 需要配置 auth.sso.appCode")
	}
	if strings.TrimSpace(s.AppSecret) == "" {
		return errors.New("SSO 需要配置 auth.sso.appSecret 或环境变量 ANALYTICS_SSO_APP_SECRET")
	}
	base, err := url.Parse(s.BaseURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return errors.New("auth.sso.baseUrl 必须为 HTTPS 基础地址")
	}
	if s.LoginURL != "" {
		u, err := url.Parse(s.LoginURL)
		if err != nil || u.Scheme != "https" || u.Host != base.Host || u.User != nil {
			return errors.New("auth.sso.loginUrl 必须与 baseUrl 同源")
		}
	}
	if s.RequestTimeout <= 0 || s.RequestTimeout > 20*time.Second || s.IdleTimeout < time.Minute || s.Expire < s.IdleTimeout || s.Expire > 30*24*time.Hour {
		return errors.New("SSO 请求超时需在 (0,20s]，会话时长需满足 1m ≤ idleTimeout ≤ expire ≤ 720h")
	}
	for _, id := range s.BootstrapAdminIDs {
		if id <= 0 {
			return errors.New("SSO 初始管理员 ID 必须为正整数")
		}
	}
	return nil
}
