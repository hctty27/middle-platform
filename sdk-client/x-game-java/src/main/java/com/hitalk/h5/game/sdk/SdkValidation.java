package com.hitalk.h5.game.sdk;

import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.util.regex.Pattern;

/** 中台 SDK 协议参数与配置校验工具。 */
final class SdkValidation {
    static final long MAX_AMOUNT = 9007199254740991L;
    static final int MAX_ATTACH_BYTES = 4096;
    static final int MAX_EVENT_NAME_BYTES = 128;
    static final int MAX_EVENT_BODY_BYTES = 64 * 1024;
    static final long TIMESTAMP_WINDOW_SECONDS = 300L;

    private static final Pattern APP_ID_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._:-]{0,127}");
    private static final Pattern ORDER_ID_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._:-]{0,127}");
    private static final Pattern NONCE_PATTERN = Pattern.compile("[0-9a-f]{16}");
    private static final Pattern SIGNATURE_PATTERN = Pattern.compile("[0-9a-f]{64}");
    private static final Pattern ENCODED_TRAVERSAL_PATTERN = Pattern.compile("%(?:2e|2f|5c)", Pattern.CASE_INSENSITIVE);

    private SdkValidation() {
    }

    static String requireBaseUrl(String baseUrl) {
        if (baseUrl == null) {
            throw new IllegalArgumentException("SDK配置不合法");
        }
        String trimmed = baseUrl.trim();
        if (trimmed.indexOf('\\') >= 0 || containsWhitespace(trimmed)) {
            throw new IllegalArgumentException("sdk_url不合法");
        }
        URI uri = URI.create(trimmed);
        boolean validScheme = "http".equalsIgnoreCase(uri.getScheme()) || "https".equalsIgnoreCase(uri.getScheme());
        String rawPath = uri.getRawPath();
        if (!validScheme
                || uri.getHost() == null
                || uri.getUserInfo() != null
                || uri.getQuery() != null
                || uri.getFragment() != null
                || hasTraversal(rawPath)) {
            throw new IllegalArgumentException("sdk_url不合法");
        }
        return trimmed.replaceAll("/+$", "");
    }

    static String requireSecret(String secret) {
        if (secret == null || secret.trim().isEmpty()) {
            throw new IllegalArgumentException("SDK配置不合法");
        }
        return secret;
    }

    static boolean isValidAppId(String appId) {
        return appId != null && APP_ID_PATTERN.matcher(appId).matches();
    }

    static String requireAppId(String appId) {
        if (!isValidAppId(appId)) {
            throw new IllegalArgumentException("AppID不合法");
        }
        return appId;
    }

    static String requireApiPath(String path) {
        if (path == null
                || !path.startsWith("/api/")
                || path.indexOf('?') >= 0
                || path.indexOf('#') >= 0
                || path.indexOf('\\') >= 0
                || containsWhitespace(path)
                || hasTraversal(path)) {
            throw new IllegalArgumentException("请求路径不合法");
        }
        return path;
    }

    private static boolean containsWhitespace(String text) {
        for (int i = 0; i < text.length(); i++) {
            if (Character.isWhitespace(text.charAt(i))) {
                return true;
            }
        }
        return false;
    }

    private static boolean hasTraversal(String rawPath) {
        return rawPath != null && (rawPath.contains("..")
                || rawPath.contains("/./")
                || rawPath.endsWith("/.")
                || ENCODED_TRAVERSAL_PATTERN.matcher(rawPath).find());
    }

    static void requireOrderParams(String orderId, long amount, String attach) {
        if (orderId == null
                || !ORDER_ID_PATTERN.matcher(orderId).matches()
                || amount <= 0
                || amount > MAX_AMOUNT
                || attach == null
                || attach.getBytes(StandardCharsets.UTF_8).length > MAX_ATTACH_BYTES) {
            throw new IllegalArgumentException("订单参数不合法");
        }
    }

    static void requireEventName(String event) {
        if (event == null
                || event.trim().isEmpty()
                || !event.equals(event.trim())
                || event.getBytes(StandardCharsets.UTF_8).length > MAX_EVENT_NAME_BYTES) {
            throw new IllegalArgumentException("事件参数不合法");
        }
    }

    static String requireServerEventCode(String code) {
        if (code == null || code.isEmpty() || !code.equals(code.trim())
                || code.codePointCount(0, code.length()) > 128) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }
        return code;
    }

    static boolean isValidNonce(String nonce) {
        return nonce != null && NONCE_PATTERN.matcher(nonce).matches();
    }

    static boolean isValidSignature(String signature) {
        return signature != null && SIGNATURE_PATTERN.matcher(signature).matches();
    }
}