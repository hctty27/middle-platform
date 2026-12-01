package com.hitalk.h5.game.sdk;

import org.junit.Test;
import java.nio.charset.StandardCharsets;
import static org.junit.Assert.*;

public class SdkRequestVerifierTest {
    private static final String BODY = "{\"event\":\"登录\",\"empty\":\"\",\"absent\":null,\"ext\":{\"name\":\"角色\",\"numbers\":[1,false]}}";
    private static final String SIGN = "26800b27ae8f852c0e423aaa8b3f5a78d20b98b25c23ad5a1f9d30cefc78b47c";
    private static final String PATH = "/api/service/events/test";
    private static final String TS = "1793700000";
    private static final String NONCE = "0123456789abcdef";

    private boolean verify(String secret, String expectedApp, String method, String path, String app,
                           String timestamp, String nonce, String sign, String body, long now) {
        return SdkRequestVerifier.verifyAt(secret, expectedApp, method, path, app, timestamp, nonce, sign,
                body == null ? null : body.getBytes(StandardCharsets.UTF_8), now);
    }

    @Test public void validatesCrossLanguageVector() {
        assertTrue(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertTrue(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700300L));
    }

    @Test public void rejectsTamperingAndInvalidInputs() {
        assertFalse(verify("secret", "110006", "GET", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH + "x", "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH + "?a=1", "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "other", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("wrong", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("   ", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY + " ", 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN.toUpperCase(), BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", TS, "invalid", SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, BODY, 1793700301L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", "bad", NONCE, SIGN, BODY, 1793700000L));
        assertFalse(verify("secret", "110006", "POST", PATH, "110006", TS, NONCE, SIGN, null, 1793700000L));
    }
}
