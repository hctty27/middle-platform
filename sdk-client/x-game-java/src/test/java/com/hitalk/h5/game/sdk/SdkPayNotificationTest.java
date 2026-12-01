package com.hitalk.h5.game.sdk;

import org.junit.Test;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.Collections;
import static org.junit.Assert.*;

public class SdkPayNotificationTest {
    private static final String PATH = "/pay/notify";
    private static final String NONCE = "0123456789abcdef";
    private static final String BODY = "{\"order_no\":\"p\",\"game_order_id\":\"g\",\"amount\":100,\"attach\":\"测试\",\"paid_at\":1794355200}";

    private SdkPayNotification.Request request(String body, String path, String encoding, String signingSecret) {
        byte[] raw = body.getBytes(StandardCharsets.UTF_8);
        String timestamp = Long.toString(System.currentTimeMillis() / 1000);
        String signature = SdkSigner.sign(signingSecret, "POST", path, "channel", timestamp, NONCE, raw);
        return new SdkPayNotification.Request("POST", path, "application/json", encoding,
                "channel", timestamp, NONCE, signature, raw);
    }

    @Test public void verifiesAndAcknowledges() throws Exception {
        SdkPayNotification notification = SdkPayNotification.verify(request(BODY, PATH, null, "secret"), Arrays.asList("wrong", "secret"));
        assertEquals("测试", notification.getAttach());
        assertEquals(100, notification.getAmount());
        assertEquals(1794355200L, notification.getPaidAt());
        assertTrue(notification.verifyTarget("secret", "channel"));
        assertFalse(notification.verifyTarget("wrong", "channel"));
        assertFalse(notification.verifyTarget("secret", "other"));
        assertEquals(NONCE, notification.getNonce());
    }

    private void rejected(SdkPayNotification.Request request, int status) throws Exception {
        try {
            SdkPayNotification.verify(request, Collections.singletonList("secret"));
            fail();
        } catch (SdkPayNotification.InvalidNotificationException e) {
            assertEquals(status, e.getStatus());
        }
    }

    @Test public void rejectsBadSignaturesAndPayloads() throws Exception {
        rejected(request(BODY, PATH, null, "wrong"), 401);
        String timestamp = Long.toString(System.currentTimeMillis() / 1000);
        byte[] original = BODY.getBytes(StandardCharsets.UTF_8);
        String signature = SdkSigner.sign("secret", "POST", PATH, "channel", timestamp, NONCE, original);
        rejected(new SdkPayNotification.Request("POST", PATH, "application/json", null,
                "channel", timestamp, NONCE, signature, (BODY + " ").getBytes(StandardCharsets.UTF_8)), 401);
        rejected(new SdkPayNotification.Request("POST", "/api/sdk/pay/notify", "application/json", null,
                "channel", timestamp, NONCE, signature, original), 401);
        rejected(request(BODY, PATH + "?a=1", null, "secret"), 401);
        rejected(request(BODY, PATH, "gzip", "secret"), 400);
        rejected(request(BODY.replace("100", "1.5"), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("100", "0"), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("1794355200", "\"2026-11-11T00:00:00Z\""), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("1794355200", "\"1794355200\""), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("1794355200", "0"), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("1794355200", "-1"), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("1794355200", "1.5"), PATH, null, "secret"), 400);
        rejected(request(BODY.replace("\"amount\":100", "\"amount\":100,\"amount\":100"), PATH, null, "secret"), 400);
        byte[] invalidUtf8 = new byte[]{(byte) 0xc3, (byte) 0x28};
        String invalidSignature = SdkSigner.sign("secret", "POST", PATH, "channel", timestamp, NONCE, invalidUtf8);
        rejected(new SdkPayNotification.Request("POST", PATH, "application/json", null,
                "channel", timestamp, NONCE, invalidSignature, invalidUtf8), 400);
    }

    @Test public void boundsInput() throws Exception {
        assertEquals(16384, SdkPayNotification.readBody(new ByteArrayInputStream(new byte[16384])).length);
        try {
            SdkPayNotification.readBody(new ByteArrayInputStream(new byte[16385]));
            fail();
        } catch (IOException expected) { }
    }
}
