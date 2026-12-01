package com.hitalk.h5.game.sdk;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;

/** 验证中台发往游戏的请求；调用方应限制请求体大小并保留原始字节。 */
public final class SdkRequestVerifier {
    private SdkRequestVerifier() {
    }

    /**
     * @param secret        游戏密钥
     * @param expectedAppId 游戏根据可信配置确定的 AppID
     * @param method        实际 HTTP 方法
     * @param requestTarget 实际原始编码路径及查询串，不使用转发头
     * @param appId         请求头 x-app-id
     * @param timestamp     请求头 x-timestamp
     * @param nonce         请求头 x-nonce
     * @param signature     请求头 x-signature
     * @param body          收到的原始请求体字节
     * @return 签名和格式是否有效；不包含业务校验或 nonce 去重
     */
    public static boolean verify(String secret, String expectedAppId, String method, String requestTarget,
                                 String appId, String timestamp, String nonce, String signature, byte[] body) {
        return verifyAt(secret, expectedAppId, method, requestTarget, appId, timestamp, nonce, signature, body,
                System.currentTimeMillis() / 1000L);
    }

    static boolean verifyAt(String secret, String expectedAppId, String method, String requestTarget,
                            String appId, String timestamp, String nonce, String signature,
                            byte[] body, long now) {
        if (!isValidHeaderAndTarget(secret, expectedAppId, method, requestTarget, appId, nonce, signature, body)) {
            return false;
        }
        if (!isWithinTimestampWindow(timestamp, now)) {
            return false;
        }
        String expected = SdkSigner.sign(secret, method, requestTarget, appId, timestamp, nonce, body);
        return MessageDigest.isEqual(
                expected.getBytes(StandardCharsets.US_ASCII),
                signature.getBytes(StandardCharsets.US_ASCII));
    }

    private static boolean isValidHeaderAndTarget(String secret, String expectedAppId, String method,
                                                  String requestTarget, String appId, String nonce,
                                                  String signature, byte[] body) {
        if (secret == null || secret.trim().isEmpty() || expectedAppId == null || expectedAppId.isEmpty()) {
            return false;
        }
        if (!expectedAppId.equals(appId) || containsLineBreak(appId)) {
            return false;
        }
        if (!"POST".equals(method) || requestTarget == null || !requestTarget.startsWith("/")) {
            return false;
        }
        if (requestTarget.indexOf('?') >= 0 || requestTarget.indexOf('#') >= 0 || containsLineBreak(requestTarget)) {
            return false;
        }
        return SdkValidation.isValidNonce(nonce)
                && SdkValidation.isValidSignature(signature)
                && body != null;
    }

    private static boolean isWithinTimestampWindow(String timestamp, long now) {
        if (timestamp == null) {
            return false;
        }
        try {
            long seconds = Long.parseLong(timestamp);
            return Long.toString(seconds).equals(timestamp)
                    && seconds >= now - SdkValidation.TIMESTAMP_WINDOW_SECONDS
                    && seconds <= now + SdkValidation.TIMESTAMP_WINDOW_SECONDS;
        } catch (NumberFormatException e) {
            return false;
        }
    }

    private static boolean containsLineBreak(String text) {
        return text.indexOf('\r') >= 0 || text.indexOf('\n') >= 0;
    }
}