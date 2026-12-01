package com.hitalk.h5.game.sdk;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;

/** HITALK-HMAC-SHA256 签名与 Nonce 生成。 */
final class SdkSigner {
    private static final SecureRandom RANDOM = new SecureRandom();
    private static final char[] HEX_DIGITS = "0123456789abcdef".toCharArray();

    private SdkSigner() {
    }

    static String nonce() {
        byte[] bytes = new byte[8];
        RANDOM.nextBytes(bytes);
        return hex(bytes);
    }

    static String sign(String secret, String method, String path, String appId,
                       String timestamp, String nonce, byte[] body) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            String prefix = "HITALK-HMAC-SHA256\n"
                    + method + "\n"
                    + path + "\n"
                    + appId + "\n"
                    + timestamp + "\n"
                    + nonce + "\n";
            mac.update(prefix.getBytes(StandardCharsets.UTF_8));
            return hex(mac.doFinal(body));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("当前JVM不支持HMAC-SHA-256", e);
        }
    }

    static String signGameBody(String secret, String method, String path,
                               String timestamp, String nonce, byte[] body) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA256"));
            String prefix = "HITALK-HMAC-SHA256\n"
                    + method + "\n"
                    + path + "\n"
                    + timestamp + "\n"
                    + nonce + "\n";
            mac.update(prefix.getBytes(StandardCharsets.UTF_8));
            return hex(mac.doFinal(body));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("当前JVM不支持HMAC-SHA-256", e);
        }
    }

    private static String hex(byte[] bytes) {
        StringBuilder out = new StringBuilder(bytes.length * 2);
        for (byte b : bytes) {
            out.append(HEX_DIGITS[(b & 0xff) >>> 4]).append(HEX_DIGITS[b & 0x0f]);
        }
        return out.toString();
    }
}