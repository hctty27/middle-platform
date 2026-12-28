package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hitall.com/middle-platform/shared/signature"
)

type Profile struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
	Avatar   string `json:"avatar"`
}

type Event struct {
	ID   string `json:"event_id"`
	Time int64  `json:"event_time"`
	Type string `json:"event"`
	Data struct {
		UserID int64  `json:"user_id"`
		Reason string `json:"reason"`
	} `json:"data"`
}

func digest(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return sum[:]
}

func randomToken(size int) string {
	buf := make([]byte, size)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

// SSO 固定协议为排序后以短横线拼接的 SHA-1 hex，并非中台的 HMAC。
func sign(secret, ts, nonce string) string {
	parts := []string{secret, ts, nonce}
	sort.Strings(parts)
	sum := sha1.Sum([]byte(strings.Join(parts, "-")))
	return hex.EncodeToString(sum[:])
}

func (a *SSO) exchange(ctx context.Context, ticket string) (Profile, error) {
	body, _ := json.Marshal(map[string]string{"ticket": ticket})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.cfg.BaseURL, "/")+"/oauth/ticket", bytes.NewReader(body))
	if err != nil {
		return Profile{}, err
	}
	ts, nonce := strconv.FormatInt(time.Now().Unix(), 10), randomToken(8)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-oauth-app", a.cfg.AppCode)
	req.Header.Set("x-oauth-timestamp", ts)
	req.Header.Set("x-oauth-nonce", nonce)
	req.Header.Set("x-oauth-sign", sign(a.cfg.AppSecret, ts, nonce))
	res, err := a.client.Do(req)
	if err != nil {
		return Profile{}, err
	}
	defer res.Body.Close()
	var reply struct {
		Code *int    `json:"code"`
		Data Profile `json:"data"`
	}
	if res.StatusCode != http.StatusOK {
		return Profile{}, errors.New("SSO ticket exchange failed")
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &reply) != nil || reply.Code == nil || *reply.Code != 0 || reply.Data.ID <= 0 || strings.TrimSpace(reply.Data.Username) == "" {
		return Profile{}, errors.New("invalid SSO identity")
	}
	if reply.Data.Name == "" {
		reply.Data.Name = reply.Data.Username
	}
	return reply.Data, nil
}

var webhookNonce = regexp.MustCompile(`^[a-z0-9]{16}$`)
var eventID = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func (a *SSO) webhook(w http.ResponseWriter, r *http.Request) {
	ts, nonce := r.Header.Get("x-webhook-timestamp"), r.Header.Get("x-webhook-nonce")
	now := time.Now()
	stamp, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || ts != strconv.FormatInt(stamp, 10) || stamp < now.Unix()-5 || stamp > now.Unix()+5 || !webhookNonce.MatchString(nonce) || !hmac.Equal([]byte(r.Header.Get("x-webhook-sign")), []byte(sign(a.cfg.AppSecret, ts, nonce))) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	if err := signature.AcceptNonce(r.Context(), a.nonces, "analytics-webhook", nonce, ts, now, 30*time.Second); err != nil {
		http.Error(w, "invalid nonce", http.StatusUnauthorized)
		return
	}
	var e Event
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if err != nil || json.Unmarshal(raw, &e) != nil || !eventID.MatchString(e.ID) || e.Type != "user_banned" || e.Time <= 0 || e.Data.UserID <= 0 || (e.Data.Reason != "banned" && e.Data.Reason != "resigned") {
		http.Error(w, "invalid event", http.StatusBadRequest)
		return
	}
	e.ID = strings.ToLower(e.ID)
	if err = a.store.Ban(r.Context(), e); err != nil {
		http.Error(w, "event not committed", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}
