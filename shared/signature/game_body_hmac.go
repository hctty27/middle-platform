package signature

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// GameHMACNonceReplay and GameHMACNonceStoreUnavailable classify replay-guard failures.
const (
	GameHMACNonceReplay             GameHMACReason = "nonce_replay"
	GameHMACNonceStoreUnavailable   GameHMACReason = "nonce_store_unavailable"
)

// SignGameBodyRequest signs a game-level request. The game identity is part of the
// signed raw JSON body, so no x-game-code or x-app-id header is required.
func SignGameBodyRequest(secret []byte, method, path, timestamp, nonce string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("HITALK-HMAC-SHA256\n" + method + "\n" + path + "\n" + timestamp + "\n" + nonce + "\n"))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyGameBodyHMACResult authenticates a game-level request and accepts each
// nonce only once in this process. The nonce store is bounded and fails closed.
func VerifyGameBodyHMACResult(r *http.Request, secret []byte, gameCode string, body []byte, now time.Time) GameHMACResult {
	timestamps := r.Header.Values("x-timestamp")
	nonces := r.Header.Values("x-nonce")
	signatures := r.Header.Values("x-signature")
	if len(secret) == 0 || strings.TrimSpace(gameCode) == "" || r.Method != http.MethodPost ||
		len(timestamps) != 1 || len(nonces) != 1 || len(signatures) != 1 {
		return GameHMACResult{Reason: GameHMACInvalidHeader}
	}
	timestamp, nonce, signed := timestamps[0], nonces[0], signatures[0]
	path := r.URL.EscapedPath()
	if path == "" || strings.ContainsAny(path, "\r\n") || r.URL.RawQuery != "" || r.URL.ForceQuery ||
		len(nonce) != 16 || len(signed) != 64 ||
		strings.ToLower(nonce) != nonce || strings.ToLower(signed) != signed {
		return GameHMACResult{Reason: GameHMACInvalidHeader}
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return GameHMACResult{Reason: GameHMACInvalidHeader}
	}
	if _, err := hex.DecodeString(signed); err != nil {
		return GameHMACResult{Reason: GameHMACInvalidHeader}
	}
	stamp, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil || timestamp != strconv.FormatInt(stamp, 10) {
		return GameHMACResult{Reason: GameHMACInvalidHeader}
	}
	t := time.Unix(stamp, 0)
	if now.Sub(t) > requestWindow || t.Sub(now) > requestWindow {
		return GameHMACResult{Reason: GameHMACTimestampSkew, SkewSeconds: stamp - now.Unix()}
	}
	expected := SignGameBodyRequest(secret, r.Method, path, timestamp, nonce, body)
	if !hmac.Equal([]byte(expected), []byte(signed)) {
		return GameHMACResult{Reason: GameHMACSignatureMismatch}
	}
	if err := AcceptNonce(r.Context(), DefaultNonceStore(), "game-server-open:"+gameCode, nonce, timestamp, now, requestWindow); err != nil {
		if err == ErrNonceReplay {
			return GameHMACResult{Reason: GameHMACNonceReplay}
		}
		return GameHMACResult{Reason: GameHMACNonceStoreUnavailable}
	}
	return GameHMACResult{OK: true}
}
