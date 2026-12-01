package com.hitalk.h5.game.sdk;

import com.fasterxml.jackson.annotation.JsonProperty;

import java.io.IOException;
import java.io.InputStream;
import java.util.Locale;

/**
 * 与 HTTP 框架无关的中台支付通知协议处理。
 * 验签不代替本地订单、渠道和金额校验，也不提供业务幂等或防重放保障。
 */
public final class SdkPayNotification {
    public static final int MAX_BODY = 16 * 1024;

    private static final class Payload {
        @JsonProperty("order_no")
        String orderNo;
        @JsonProperty("game_order_id")
        String gameOrderId;
        @JsonProperty("amount")
        Long amount;
        @JsonProperty("attach")
        String attach;
        @JsonProperty("paid_at")
        Long paidAt;
    }

    private final Request request;
    private final String orderNo;
    private final String gameOrderId;
    private final String attach;
    private final long amount;
    private final long paidAt;

    private SdkPayNotification(Request request, Payload payload) {
        this.request = request;
        this.orderNo = payload.orderNo;
        this.gameOrderId = payload.gameOrderId;
        this.amount = payload.amount;
        this.attach = payload.attach;
        this.paidAt = payload.paidAt;
    }

    public static byte[] readBody(InputStream input) throws IOException {
        return SdkHttp.readBounded(input, MAX_BODY);
    }

    /**
     * 候选密钥必须来自可信配置。验签通过后，调用方仍须核对目标区服及本地订单所属渠道。
     * 此处请求中的 AppID 参与签名，但不单独证明其有权处理该订单。
     */
    public static SdkPayNotification verify(Request request, Iterable<String> candidateSecrets)
            throws InvalidNotificationException {
        validateEnvelope(request);
        if (!matchesAnySecret(request, candidateSecrets)) {
            throw new InvalidNotificationException(401);
        }
        return parsePayload(request);
    }

    private static void validateEnvelope(Request request) throws InvalidNotificationException {
        if (request == null || request.body == null || request.body.length > MAX_BODY) {
            throw new InvalidNotificationException(400);
        }
        if (request.contentType == null
                || !request.contentType.toLowerCase(Locale.ROOT).matches("application/json(?:\\s*;.*)?")) {
            throw new InvalidNotificationException(400);
        }
        if (request.contentEncoding != null && !"identity".equalsIgnoreCase(request.contentEncoding)) {
            throw new InvalidNotificationException(400);
        }
    }

    private static boolean matchesAnySecret(Request request, Iterable<String> candidateSecrets) {
        if (candidateSecrets == null || !SdkValidation.isValidAppId(request.appId)) {
            return false;
        }
        boolean verified = false;
        for (String secret : candidateSecrets) {
            if (request.verify(secret, request.appId)) {
                verified = true;
            }
        }
        return verified;
    }

    private static SdkPayNotification parsePayload(Request request) throws InvalidNotificationException {
        try {
            Payload payload = SdkJson.readStrict(request.body, Payload.class);
            if (payload == null
                    || payload.orderNo == null || payload.orderNo.isEmpty()
                    || payload.gameOrderId == null || payload.gameOrderId.isEmpty()
                    || payload.attach == null
                    || payload.amount == null || payload.amount <= 0
                    || payload.paidAt == null || payload.paidAt <= 0) {
                throw new InvalidNotificationException(400);
            }
            return new SdkPayNotification(request, payload);
        } catch (IOException | RuntimeException e) {
            throw new InvalidNotificationException(400);
        }
    }

    /** 使用目标区服的可信密钥和预期渠道再次验签；订单归属仍须由业务校验。 */
    public boolean verifyTarget(String secret, String expectedAppId) {
        return request.verify(secret, expectedAppId);
    }

    public String getAppId() { return request.appId; }
    public String getNonce() { return request.nonce; }
    public String getOrderNo() { return orderNo; }
    public String getGameOrderId() { return gameOrderId; }
    public long getAmount() { return amount; }
    public String getAttach() { return attach; }
    /** 支付完成时间（Unix 秒时间戳）。 */
    public long getPaidAt() { return paidAt; }

    /** path 必须是实际收到的原始编码路径，body 必须是未经解析或重序列化的原始字节。 */
    public static final class Request {
        private final String method;
        private final String path;
        private final String contentType;
        private final String contentEncoding;
        private final String appId;
        private final String timestamp;
        private final String nonce;
        private final String signature;
        private final byte[] body;

        public Request(String method, String path, String contentType, String contentEncoding,
                       String appId, String timestamp, String nonce, String signature, byte[] body) {
            this.method = method;
            this.path = path;
            this.contentType = contentType;
            this.contentEncoding = contentEncoding;
            this.appId = appId;
            this.timestamp = timestamp;
            this.nonce = nonce;
            this.signature = signature;
            this.body = body == null ? null : body.clone();
        }

        private boolean verify(String secret, String expectedAppId) {
            return SdkRequestVerifier.verify(secret, expectedAppId, method, path,
                    appId, timestamp, nonce, signature, body);
        }
    }

    public static final class InvalidNotificationException extends Exception {
        private final int status;

        private InvalidNotificationException(int status) {
            super("支付通知不合法");
            this.status = status;
        }

        public int getStatus() {
            return status;
        }
    }
}