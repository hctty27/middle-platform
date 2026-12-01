package com.hitalk.h5.game.sdk;

import org.junit.Test;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.Map;

import static org.junit.Assert.*;

public class SdkInternalsTest {
    @Test
    public void encodesNestedValuesAndSignsExactBodyValues() throws Exception {
        Map<String, Object> nested = new LinkedHashMap<>();
        nested.put("name", "角色");
        nested.put("numbers", Arrays.asList(1, false));
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("event", "登录");
        body.put("empty", "");
        body.put("absent", null);
        body.put("ext", nested);

        String encoded = SdkJson.encode(body);
        assertEquals("{\"event\":\"登录\",\"empty\":\"\",\"absent\":null,\"ext\":{\"name\":\"角色\",\"numbers\":[1,false]}}", encoded);
        assertEquals("26800b27ae8f852c0e423aaa8b3f5a78d20b98b25c23ad5a1f9d30cefc78b47c",
                SdkSigner.sign("secret", "POST", "/api/service/events/test", "110006", "1793700000", "0123456789abcdef", encoded.getBytes(StandardCharsets.UTF_8)));
    }

    @Test
    public void preservesEscapedNestedValuesAndNumericResponses() throws Exception {
        Map<String, Object> nested = new LinkedHashMap<>();
        nested.put("text", "一行\n\"内容\"");
        nested.put("number", new java.math.BigDecimal("12.50"));
        Map<String, Object> body = new LinkedHashMap<>();
        body.put("ext", nested);
        body.put("flag", false);
        String encoded = SdkJson.encode(body);
        assertEquals("{\"ext\":{\"text\":\"一行\\n\\\"内容\\\"\",\"number\":12.50},\"flag\":false}", encoded);
        Map<String, Object> result = SdkJson.parseMap("{\"code\":0,\"values\":[1,1.25]}");
        assertEquals(0, ((Number) result.get("code")).intValue());
        assertEquals(Arrays.asList(1, 1.25), result.get("values"));
    }

    @Test
    public void rejectsUnsupportedValues() {
        for (Object value : Arrays.asList(Double.NaN, Float.POSITIVE_INFINITY, new Object())) {
            Map<String, Object> body = new LinkedHashMap<>();
            body.put("value", value);
            try {
                SdkJson.encode(body);
                fail("accepted invalid value");
            } catch (IllegalArgumentException expected) {
                assertNotNull(expected.getMessage());
            }
        }
    }

    @Test
    public void rejectsInvalidJsonResponses() {
        for (String input : Arrays.asList("{\"a\":1,\"a\":2}", "{\"code\":0} trailing", "[1,]")) {
            try {
                SdkJson.parseMap(input);
                fail("accepted invalid JSON: " + input);
            } catch (IOException expected) {
                assertEquals("SDK响应JSON不合法", expected.getMessage());
            }
        }
    }
}