package com.hitalk.h5.game.sdk;

import com.fasterxml.jackson.core.JsonGenerator;
import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.core.type.TypeReference;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.JsonSerializer;
import com.fasterxml.jackson.databind.MapperFeature;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.SerializerProvider;
import com.fasterxml.jackson.databind.json.JsonMapper;
import com.fasterxml.jackson.databind.module.SimpleModule;

import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Map;

/** 严格 JSON 编解码器，统一供客户端与通知验签复用。 */
final class SdkJson {
    private static final TypeReference<Map<String, Object>> MAP_TYPE = new TypeReference<Map<String, Object>>() {
    };

    private static final ObjectMapper MAPPER = JsonMapper.builder()
            .enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION)
            .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
            .disable(DeserializationFeature.ACCEPT_FLOAT_AS_INT)
            .disable(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES)
            .disable(MapperFeature.ALLOW_COERCION_OF_SCALARS)
            .addModule(new SimpleModule()
                    .addSerializer(Double.class, finiteDoubleSerializer())
                    .addSerializer(Float.class, finiteFloatSerializer()))
            .build();

    private SdkJson() {
    }

    static byte[] encodeBytes(Object value) {
        try {
            return MAPPER.writeValueAsBytes(value);
        } catch (IllegalArgumentException e) {
            throw e;
        } catch (IOException e) {
            throw new IllegalArgumentException("JSON编码失败", e);
        }
    }

    static String encode(Object value) {
        return new String(encodeBytes(value), StandardCharsets.UTF_8);
    }

    static JsonNode readTree(byte[] bytes) throws IOException {
        return readTree(decodeUtf8(bytes));
    }

    static JsonNode readTree(String text) throws IOException {
        if (text == null || text.trim().isEmpty()) {
            throw new IOException("SDK响应JSON不合法");
        }
        try {
            return MAPPER.readTree(text);
        } catch (IOException e) {
            throw new IOException("SDK响应JSON不合法", e);
        }
    }

    static <T> T readStrict(byte[] bytes, Class<T> type) throws IOException {
        return MAPPER.readValue(decodeUtf8(bytes), type);
    }

    static Map<String, Object> toMap(JsonNode node) {
        return MAPPER.convertValue(node, MAP_TYPE);
    }

    static Map<String, Object> parseMap(String text) throws IOException {
        JsonNode node = readTree(text);
        if (node == null || !node.isObject()) {
            throw new IOException("SDK响应JSON不合法");
        }
        return toMap(node);
    }

    private static String decodeUtf8(byte[] bytes) throws IOException {
        if (bytes == null || bytes.length == 0) {
            throw new IOException("SDK响应JSON不合法");
        }
        return StandardCharsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT)
                .decode(ByteBuffer.wrap(bytes))
                .toString();
    }

    private static JsonSerializer<Double> finiteDoubleSerializer() {
        return new JsonSerializer<Double>() {
            @Override
            public void serialize(Double value, JsonGenerator gen, SerializerProvider serializers) throws IOException {
                if (!Double.isFinite(value)) {
                    throw new IllegalArgumentException("JSON数值不合法");
                }
                gen.writeNumber(value);
            }
        };
    }

    private static JsonSerializer<Float> finiteFloatSerializer() {
        return new JsonSerializer<Float>() {
            @Override
            public void serialize(Float value, JsonGenerator gen, SerializerProvider serializers) throws IOException {
                if (!Float.isFinite(value)) {
                    throw new IllegalArgumentException("JSON数值不合法");
                }
                gen.writeNumber(value);
            }
        };
    }
}