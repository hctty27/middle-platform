package auth

import (
	"errors"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"hitall.com/middle-platform/shared/signature"
)

func TestGameRequestSignature(t *testing.T) {
	body := []byte(`{"event":"login","ext":{"roleId":"100","roleLevel":80}}`)
	now := time.Now()
	timestamp := strconv.FormatInt(now.Unix(), 10)
	nonce := "0011223344556677"
	req := httptest.NewRequest("POST", "/api/service/events/test", nil)
	req.Header.Set("x-app-id", "110006")
	req.Header.Set("x-timestamp", timestamp)
	req.Header.Set("x-nonce", nonce)
	req.Header.Set("x-signature", signature.SignGameRequest([]byte("game-secret"), req.Method, req.URL.EscapedPath(), "110006", timestamp, nonce, body))
	if err := VerifyGameRequest(req, "110006", "game-secret", body, now); err != nil {
		t.Fatal(err)
	}
	err := VerifyGameRequest(req, "110006", "game-secret", []byte(`{"event":"logout"}`), now)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatal("tampered body accepted")
	}
	if reason, _, ok := FailureReason(err); !ok || reason != signature.GameHMACSignatureMismatch {
		t.Fatalf("expected signature_mismatch, got ok=%v reason=%q", ok, reason)
	}
	err = VerifyGameRequest(req, "110006", "game-secret", body, now.Add(6*time.Minute))
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatal("expired request accepted")
	}
	if reason, skew, ok := FailureReason(err); !ok || reason != signature.GameHMACTimestampSkew || skew >= 0 {
		t.Fatalf("expected negative timestamp_skew, got ok=%v reason=%q skew=%d", ok, reason, skew)
	}
	err = VerifyGameRequest(req, "another", "game-secret", body, now)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatal("wrong app accepted")
	}
	if reason, _, ok := FailureReason(err); !ok || reason != signature.GameHMACInvalidHeader {
		t.Fatalf("expected invalid_header, got ok=%v reason=%q", ok, reason)
	}
}
