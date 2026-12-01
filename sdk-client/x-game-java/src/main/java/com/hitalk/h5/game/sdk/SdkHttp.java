package com.hitalk.h5.game.sdk;

import com.fasterxml.jackson.databind.JsonNode;
import okhttp3.HttpUrl;
import okhttp3.MediaType;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;
import okhttp3.ResponseBody;
import okio.BufferedSink;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InterruptedIOException;
import java.util.concurrent.TimeUnit;
import java.util.regex.Pattern;

/** 中台 HTTP 传输层：禁止重定向与自动重试，限制响应体大小与总耗时。 */
final class SdkHttp {
    enum Profile {
        STANDARD(CLIENT),
        SUBSCRIBE(SUBSCRIBE_CLIENT);

        private final OkHttpClient client;

        Profile(OkHttpClient client) {
            this.client = client;
        }
    }

    static final class HttpResult {
        final byte[] body;
        final String requestId;

        HttpResult(byte[] body, String requestId) {
            this.body = body;
            this.requestId = requestId;
        }
    }

    static final class BodyTooLargeException extends IOException {
        BodyTooLargeException() {
            super("请求体超过大小上限");
        }
    }

    private static final class ErrorPayload {
        final Long code;
        final String message;

        ErrorPayload(Long code, String message) {
            this.code = code;
            this.message = message;
        }
    }

    private static final int MAX_RESPONSE_BYTES = 65536;
    private static final int MAX_SERVER_MESSAGE_CHARS = 160;
    private static final Pattern REQUEST_ID_PATTERN = Pattern.compile("[A-Za-z0-9._-]{1,64}");
    private static final MediaType JSON = MediaType.get("application/json; charset=utf-8");

    private static final OkHttpClient CLIENT = new OkHttpClient.Builder()
            .connectTimeout(3, TimeUnit.SECONDS)
            .writeTimeout(5, TimeUnit.SECONDS)
            .readTimeout(5, TimeUnit.SECONDS)
            .callTimeout(10, TimeUnit.SECONDS)
            .followRedirects(false)
            .followSslRedirects(false)
            .retryOnConnectionFailure(false)
            .build();

    private static final OkHttpClient SUBSCRIBE_CLIENT = CLIENT.newBuilder()
            .readTimeout(10, TimeUnit.SECONDS)
            .callTimeout(15, TimeUnit.SECONDS)
            .build();

    private SdkHttp() {
    }

    static HttpResult post(HttpUrl url, byte[] bytes, String appId, String timestamp,
                           String nonce, String signature, Profile profile) throws IOException {
        return postInternal(url, bytes, appId, timestamp, nonce, signature, profile);
    }

    static HttpResult postGameBody(HttpUrl url, byte[] bytes, String timestamp,
                                   String nonce, String signature, Profile profile) throws IOException {
        return postInternal(url, bytes, null, timestamp, nonce, signature, profile);
    }

    private static HttpResult postInternal(HttpUrl url, byte[] bytes, String appId, String timestamp,
                                           String nonce, String signature, Profile profile) throws IOException {
        RequestBody requestBody = new RequestBody() {
            @Override
            public MediaType contentType() {
                return JSON;
            }

            @Override
            public long contentLength() {
                return bytes.length;
            }

            // 订单与写请求不能因服务端响应被客户端自动重发。
            @Override
            public boolean isOneShot() {
                return true;
            }

            @Override
            public void writeTo(BufferedSink sink) throws IOException {
                sink.write(bytes);
            }
        };

        Request.Builder requestBuilder = new Request.Builder()
                .url(url)
                .post(requestBody);
        if (appId != null) {
            requestBuilder.header("x-app-id", appId);
        }
        Request request = requestBuilder
                .header("x-timestamp", timestamp)
                .header("x-nonce", nonce)
                .header("x-signature", signature)
                .build();

        try (Response response = profile.client.newCall(request).execute()) {
            String requestId = sanitizeRequestId(response.header("X-Request-ID"));
            ResponseBody responseBody = response.body();
            if (response.code() != 200) {
                ErrorPayload error = extractErrorPayload(responseBody);
                throw new SdkException(SdkException.Category.HTTP, response.code(),
                        error.code, requestId, error.message, null);
            }
            if (responseBody == null) {
                throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null,
                        requestId, null, null);
            }
            try {
                return new HttpResult(readBounded(responseBody.byteStream(), MAX_RESPONSE_BYTES), requestId);
            } catch (BodyTooLargeException e) {
                throw new SdkException(SdkException.Category.INVALID_RESPONSE, null, null,
                        requestId, null, null);
            }
        } catch (SdkException e) {
            throw e;
        } catch (InterruptedIOException e) {
            // 覆盖 SocketTimeoutException 与 OkHttp callTimeout 触发的超时中断。
            throw new SdkException(SdkException.Category.TIMEOUT, null, null,
                    null, null, safeCauseType(e));
        } catch (IOException e) {
            throw new SdkException(SdkException.Category.NETWORK, null, null,
                    null, null, safeCauseType(e));
        }
    }

    static byte[] readBounded(InputStream input, int maxBytes) throws IOException {
        try (ByteArrayOutputStream output = new ByteArrayOutputStream()) {
            byte[] buffer = new byte[1024];
            int count;
            while ((count = input.read(buffer)) != -1) {
                if (output.size() + count > maxBytes) {
                    throw new BodyTooLargeException();
                }
                output.write(buffer, 0, count);
            }
            return output.toByteArray();
        }
    }

    private static ErrorPayload extractErrorPayload(ResponseBody body) {
        try {
            if (body == null) {
                return new ErrorPayload(null, null);
            }
            JsonNode root = SdkJson.readTree(readBounded(body.byteStream(), MAX_RESPONSE_BYTES));
            if (root == null || !root.isObject()) {
                return new ErrorPayload(null, null);
            }
            JsonNode codeNode = root.get("code");
            Long code = codeNode != null && codeNode.isIntegralNumber() && codeNode.canConvertToLong()
                    ? codeNode.longValue()
                    : null;
            JsonNode messageNode = root.get("message");
            String message = messageNode != null && messageNode.isTextual()
                    ? sanitizeServerMessage(messageNode.textValue())
                    : null;
            return new ErrorPayload(code, message);
        } catch (IOException | RuntimeException e) {
            return new ErrorPayload(null, null);
        }
    }

    static String sanitizeRequestId(String raw) {
        if (raw == null) {
            return null;
        }
        String trimmed = raw.trim();
        return REQUEST_ID_PATTERN.matcher(trimmed).matches() ? trimmed : null;
    }

    static String sanitizeServerMessage(String input) {
        if (input == null) {
            return null;
        }
        StringBuilder cleaned = new StringBuilder(Math.min(input.length(), MAX_SERVER_MESSAGE_CHARS + 4));
        boolean pendingSpace = false;
        boolean truncated = false;
        for (int i = 0; i < input.length(); i++) {
            char ch = input.charAt(i);
            if (Character.isISOControl(ch) || Character.isWhitespace(ch)) {
                if (cleaned.length() > 0) {
                    pendingSpace = true;
                }
            } else {
                if (pendingSpace) {
                    if (cleaned.length() >= MAX_SERVER_MESSAGE_CHARS) {
                        truncated = true;
                        break;
                    }
                    cleaned.append(' ');
                    pendingSpace = false;
                }
                if (cleaned.length() >= MAX_SERVER_MESSAGE_CHARS) {
                    truncated = true;
                    break;
                }
                cleaned.append(ch);
            }
        }
        if (cleaned.length() == 0) {
            return null;
        }
        if (truncated) {
            cleaned.append("...");
        }
        return cleaned.toString();
    }

    static String safeCauseType(Throwable e) {
        return e != null ? e.getClass().getSimpleName() : null;
    }
}