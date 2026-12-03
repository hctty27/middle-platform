package com.hitalk.h5.game.sdk;

import com.fasterxml.jackson.databind.JsonNode;
import okhttp3.HttpUrl;

import java.io.IOException;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;
import java.util.function.Supplier;

/** 中台 SDK 服务端客户端（线程安全，支持 Java 8）。 */
public final class SdkClient {
    private static final int MAX_CACHED_CLIENTS = 64;
    private static final ConcurrentHashMap<SdkConfig, SdkClient> CLIENT_CACHE = new ConcurrentHashMap<>();

    private static final class PostResult {
        final JsonNode root;
        final String requestId;

        PostResult(JsonNode root, String requestId) {
            this.root = root;
            this.requestId = requestId;
        }
    }

    private final SdkConfig config;

    public SdkClient(SdkConfig config) {
        if (config == null) {
            throw new IllegalArgumentException("SDK配置不合法");
        }
        this.config = config;
    }

    public SdkClient(String baseUrl, String secret, SdkEnv env) {
        this(SdkConfig.of(baseUrl, secret, env));
    }

    /**
     * @param baseUrl SDK 服务地址
     * @param secret  游戏密钥，对应 sdk_secret
     * @param env     环境：prod 或 test
     */
    public SdkClient(String baseUrl, String secret, String env) {
        this(SdkConfig.of(baseUrl, secret, env));
    }

    public static SdkClient getOrCreate(SdkConfig config) {
        if (config == null) {
            throw new IllegalArgumentException("SDK配置不合法");
        }
        SdkClient cached = CLIENT_CACHE.get(config);
        if (cached != null) {
            return cached;
        }
        if (CLIENT_CACHE.size() >= MAX_CACHED_CLIENTS) {
            CLIENT_CACHE.clear();
        }
        return CLIENT_CACHE.computeIfAbsent(config, SdkClient::new);
    }

    public static SdkClient getOrCreate(String baseUrl, String secret, SdkEnv env) {
        return getOrCreate(SdkConfig.of(baseUrl, secret, env));
    }

    public static SdkClient tryGetOrCreate(String baseUrl, String secret, SdkEnv env) {
        try {
            return getOrCreate(baseUrl, secret, env);
        } catch (IllegalArgumentException e) {
            return null;
        }
    }

    public static boolean isValidAppId(String appId) {
        return SdkValidation.isValidAppId(appId);
    }

    public static void configureLogging(Consumer<String> infoLogger, Consumer<String> warnLogger) {
        SdkAsync.DEFAULT.configureLogging(infoLogger, warnLogger);
    }

    public static void shutdown() {
        SdkAsync.DEFAULT.shutdown();
    }

    public SdkConfig getConfig() {
        return config;
    }

    /** 构造中台支付回调通知地址。 */
    public String paymentNotifyUrl(String appId) {
        return config.paymentNotifyUrl(appId);
    }

    /**
     * 登记订单；仅在服务端确认相同订单已登记后正常返回。
     *
     * @param appId   渠道 AppID，本游戏使用 snKey
     * @param orderId 游戏订单号
     * @param amount  金额，单位为分
     * @param attach  透传数据，不可为 null
     * @throws IOException 请求失败或登记结果未确认
     */
    public void registerOrder(String appId, String orderId, long amount, String attach) throws IOException {
        registerOrderInternal(appId, orderId, amount, attach, null, null, null);
    }

    /** 订单所属游戏用户和区服；OpenID 可为空。 */
    public static final class OrderIdentity {
        private final int userId;
        private final int areaId;
        private final String openId;

        public OrderIdentity(int userId, int areaId, String openId) {
            this.userId = userId;
            this.areaId = areaId;
            this.openId = openId;
        }
    }

    /** 登记订单并提供游戏身份；attach 仍用于原有路由。 */
    public void registerOrder(String appId, String orderId, long amount, String attach,
                              OrderIdentity identity) throws IOException {
        if (identity == null) {
            throw new IllegalArgumentException("订单身份不合法");
        }
        registerOrderInternal(appId, orderId, amount, attach, identity.userId, identity.areaId, identity.openId);
    }

    private void registerOrderInternal(String appId, String orderId, long amount, String attach,
                                       Integer userId, Integer areaId, String openId) throws IOException {
        SdkValidation.requireOrderParams(orderId, amount, attach);
        String validAppId = SdkValidation.requireAppId(appId);

        Map<String, Object> body = new LinkedHashMap<>();
        body.put("game_order_id", orderId);
        body.put("amount", amount);
        body.put("attach", attach);
        if (userId != null) {
            body.put("user_id", userId);
            body.put("area_id", areaId);
            if (openId != null && !openId.trim().isEmpty()) {
                body.put("open_id", openId);
            }
        }

        String path = "/api/core/orders/" + config.getEnv().value() + "/" + validAppId;
        PostResult result = postInternal(path, validAppId, body, SdkHttp.Profile.STANDARD);
        JsonNode data = result.root.get("data");
        if (data == null || !data.isObject()) {
            throw new SdkException(SdkException.OrderConfirmationReason.INVALID_DATA, result.requestId);
        }
        JsonNode orderIdNode = data.get("game_order_id");
        if (orderIdNode == null || !orderIdNode.isTextual() || !orderId.equals(orderIdNode.textValue())) {
            throw new SdkException(SdkException.OrderConfirmationReason.ORDER_ID_MISMATCH, result.requestId);
        }
        JsonNode statusNode = data.get("registration_status");
        if (statusNode == null || !statusNode.isTextual() || !"REGISTERED".equals(statusNode.textValue())) {
            throw new SdkException(SdkException.OrderConfirmationReason.STATUS_NOT_REGISTERED, result.requestId);
        }
    }

    /**
     * 上报一个事件；仅在中台确认平台接收后正常返回。
     *
     * @param appId 渠道 AppID
     * @param event 事件名称
     * @param ext   事件数据
     * @throws IOException 请求失败或上报结果未确认
     */
    public void reportEvent(String appId, String event, Map<String, ?> ext) throws IOException {
        reportEventInternal(appId, event, null, ext);
    }

    /** 标准事件上报；eventTimeMs 为事件实际发生的 Unix 毫秒。 */
    public void reportEvent(String appId, String event, long eventTimeMs, Map<String, ?> ext) throws IOException {
        if (eventTimeMs <= 0) {
            throw new IllegalArgumentException("事件时间必须为正整数毫秒");
        }
        reportEventInternal(appId, event, eventTimeMs, ext);
    }

    /** 同步上报强类型标准事件。 */
    public void reportEvent(String appId, SdkEvent event) throws IOException {
        if (event == null) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        reportEvent(appId, event.getName(), event.getEventTimeMs(), event.getExt());
    }

    /** 异步上报强类型标准事件（聊天流量与常规事件分池隔离，失败仅限流脱敏记录）。 */
    public void reportEventAsync(String appId, SdkEvent event) {
        SdkAsync.DEFAULT.submitEvent(this, appId, event);
    }

    /** 异步上报强类型标准事件；client 为 null 时记录未配置并跳过。 */
    public static void reportEventAsync(SdkClient client, String appId, SdkEvent event) {
        SdkAsync.DEFAULT.submitEvent(client, appId, event);
    }

    private void reportEventInternal(String appId, String event, Long eventTimeMs, Map<String, ?> ext) throws IOException {
        SdkValidation.requireEventName(event);
        if (ext == null) {
            throw new IllegalArgumentException("事件参数不合法");
        }

        Map<String, Object> body = new LinkedHashMap<>();
        body.put("event", event);
        if (eventTimeMs != null) {
            body.put("event_time_ms", eventTimeMs);
        }
        body.put("ext", ext);
        byte[] encoded = SdkJson.encodeBytes(body);
        if (encoded.length > SdkValidation.MAX_EVENT_BODY_BYTES) {
            throw new IllegalArgumentException("事件内容超过64 KiB");
        }

        String path = "/api/service/events/" + config.getEnv().value();
        PostResult result = postEncoded(path, appId, encoded, SdkHttp.Profile.STANDARD);
        requireBooleanTrueData(result);
    }

    /**
     * 上报区服组级事件。环境由中台根据大区节点确定，不需要 AppID。
     *
     * @param gameCode 游戏 code
     * @param regionCode 大区 code
     * @param serverGroupCode 区服组 code
     * @param event 事件名称，例如 server_open
     * @param ext 事件业务参数
     * @return 中台逐渠道包分发结果
     */
    public Map<String, Object> reportServerEvent(String gameCode, String regionCode,
                                                  String serverGroupCode, String event,
                                                  Map<String, ?> ext) throws IOException {
        return reportServerEventInternal(gameCode, regionCode, serverGroupCode, event, null, ext);
    }

    /** 标准区服事件上报；环境仍由大区节点确定。 */
    public Map<String, Object> reportServerEvent(String gameCode, String regionCode,
                                                  String serverGroupCode, String event,
                                                  long eventTimeMs, Map<String, ?> ext) throws IOException {
        if (eventTimeMs <= 0) {
            throw new IllegalArgumentException("事件时间必须为正整数毫秒");
        }
        return reportServerEventInternal(gameCode, regionCode, serverGroupCode, event, eventTimeMs, ext);
    }

    /** 同步上报强类型区服事件。 */
    public Map<String, Object> reportServerEvent(String gameCode, String regionCode,
                                                  String serverGroupCode, SdkEvent event) throws IOException {
        if (event == null) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }
        return reportServerEvent(gameCode, regionCode, serverGroupCode,
                event.getName(), event.getEventTimeMs(), event.getExt());
    }

    /** 异步上报强类型区服事件。 */
    public void reportServerEventAsync(String gameCode, String regionCode,
                                       String serverGroupCode, SdkEvent event) {
        SdkAsync.DEFAULT.submitServerEvent(this, gameCode, regionCode, serverGroupCode, event);
    }

    /** 异步上报强类型区服事件；client 为 null 时记录未配置并跳过。 */
    public static void reportServerEventAsync(SdkClient client, String gameCode, String regionCode,
                                              String serverGroupCode, SdkEvent event) {
        SdkAsync.DEFAULT.submitServerEvent(client, gameCode, regionCode, serverGroupCode, event);
    }

    private Map<String, Object> reportServerEventInternal(String gameCode, String regionCode,
                                                  String serverGroupCode, String event,
                                                  Long eventTimeMs, Map<String, ?> ext) throws IOException {
        String validGameCode = SdkValidation.requireServerEventCode(gameCode);
        String validRegionCode = SdkValidation.requireServerEventCode(regionCode);
        String validServerGroupCode = SdkValidation.requireServerEventCode(serverGroupCode);
        SdkValidation.requireEventName(event);
        if (ext == null) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }

        Map<String, Object> body = new LinkedHashMap<>();
        body.put("game_code", validGameCode);
        body.put("region_code", validRegionCode);
        body.put("server_group_code", validServerGroupCode);
        body.put("event", event);
        if (eventTimeMs != null) {
            body.put("event_time_ms", eventTimeMs);
        }
        body.put("ext", ext);
        byte[] encoded = SdkJson.encodeBytes(body);
        if (encoded.length > SdkValidation.MAX_EVENT_BODY_BYTES) {
            throw new IllegalArgumentException("区服事件内容超过64 KiB");
        }

        PostResult result = postGameBodyEncoded("/api/service/events/server", encoded, SdkHttp.Profile.STANDARD);
        JsonNode data = result.root.get("data");
        if (data == null || !data.isObject()) {
            throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null,
                    result.requestId, null, null);
        }
        return SdkJson.toMap(data);
    }

    /** 发送订阅消息，只有中台确认平台接收后才正常返回。 */
    public void sendSubscribe(String appId, Map<String, ?> body) throws IOException {
        String path = "/api/service/subscribe/" + config.getEnv().value();
        PostResult result = postInternal(path, appId, body, SdkHttp.Profile.SUBSCRIBE);
        requireBooleanTrueData(result);
    }

    /** 异步发送订阅消息到独立 IO 线程池；仅在中台确认平台接收后触发 onSuccess。 */
    public void sendSubscribeAsync(String appId, Map<String, ?> body,
                                   Runnable onSuccess, Consumer<Exception> onFailure) {
        if (body == null) {
            throw new IllegalArgumentException("请求体不合法");
        }
        sendSubscribeAsync(appId, () -> body, onSuccess, onFailure);
    }

    /** 异步发送订阅消息（延迟构造请求体以保证推送时间实时准确）；参数无效时同步抛出异常。 */
    public void sendSubscribeAsync(String appId, Supplier<? extends Map<String, ?>> bodySupplier,
                                   Runnable onSuccess, Consumer<Exception> onFailure) {
        SdkAsync.DEFAULT.submitSubscribe(this, appId, bodySupplier, onSuccess, onFailure);
    }

    /**
     * 发送带签名的 SDK 请求；path 必须以 /api/ 开头。
     *
     * @throws IOException HTTP、响应格式或业务状态异常
     */
    public Map<String, Object> post(String path, String appId, Map<String, ?> body) throws IOException {
        return SdkJson.toMap(postInternal(path, appId, body, SdkHttp.Profile.STANDARD).root);
    }

    private PostResult postInternal(String path, String appId, Map<String, ?> body,
                                    SdkHttp.Profile profile) throws IOException {
        String validAppId = SdkValidation.requireAppId(appId);
        SdkValidation.requireApiPath(path);
        if (body == null) {
            throw new IllegalArgumentException("请求体不合法");
        }
        return postEncoded(path, validAppId, SdkJson.encodeBytes(body), profile);
    }

    private PostResult postEncoded(String path, String appId, byte[] encoded,
                                   SdkHttp.Profile profile) throws IOException {
        String validAppId = SdkValidation.requireAppId(appId);
        SdkValidation.requireApiPath(path);

        HttpUrl url = HttpUrl.get(config.getBaseUrl() + path);
        if (url.query() != null || url.fragment() != null) {
            throw new IllegalArgumentException("请求路径不合法");
        }

        String timestamp = Long.toString(System.currentTimeMillis() / 1000L);
        String nonce = SdkSigner.nonce();
        String signature = SdkSigner.sign(config.getSecret(), "POST", url.encodedPath(),
                validAppId, timestamp, nonce, encoded);

        SdkHttp.HttpResult httpResult = SdkHttp.post(url, encoded, validAppId, timestamp, nonce, signature, profile);
        return new PostResult(parseAndCheckBusinessCode(httpResult.body, httpResult.requestId), httpResult.requestId);
    }

    private PostResult postGameBodyEncoded(String path, byte[] encoded, SdkHttp.Profile profile) throws IOException {
        SdkValidation.requireApiPath(path);
        HttpUrl url = HttpUrl.get(config.getBaseUrl() + path);
        if (url.query() != null || url.fragment() != null) {
            throw new IllegalArgumentException("请求路径不合法");
        }

        String timestamp = Long.toString(System.currentTimeMillis() / 1000L);
        String nonce = SdkSigner.nonce();
        String signature = SdkSigner.signGameBody(config.getSecret(), "POST", url.encodedPath(),
                timestamp, nonce, encoded);
        SdkHttp.HttpResult httpResult = SdkHttp.postGameBody(url, encoded, timestamp, nonce, signature, profile);
        return new PostResult(parseAndCheckBusinessCode(httpResult.body, httpResult.requestId), httpResult.requestId);
    }

    private static JsonNode parseAndCheckBusinessCode(byte[] responseBytes, String requestId) throws SdkException {
        final JsonNode root;
        try {
            root = SdkJson.readTree(responseBytes);
        } catch (IOException e) {
            throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null, requestId, null, null);
        }
        if (root == null || !root.isObject()) {
            throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null, requestId, null, null);
        }

        JsonNode codeNode = root.get("code");
        if (codeNode == null || !codeNode.isIntegralNumber() || !codeNode.canConvertToLong()) {
            throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null, requestId, null, null);
        }
        long businessCode = codeNode.longValue();
        if (businessCode != 0L) {
            JsonNode msgNode = root.get("message");
            String serverMessage = msgNode != null && msgNode.isTextual()
                    ? SdkHttp.sanitizeServerMessage(msgNode.textValue())
                    : null;
            throw new SdkException(SdkException.Category.BUSINESS, 200,
                    businessCode, requestId, serverMessage, null);
        }
        return root;
    }

    private static void requireBooleanTrueData(PostResult result) throws SdkException {
        JsonNode data = result.root.get("data");
        if (data == null || !data.isBoolean() || !data.booleanValue()) {
            throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null,
                    result.requestId, null, null);
        }
    }
}