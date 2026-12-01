package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.Assert.*;

public class SdkSubscribeTest {
    @Test
    public void sendsLegacyBodyWithGameSignature() throws Exception {
        AtomicReference<Throwable> failure = new AtomicReference<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/prefix/api/service/subscribe/test", exchange -> {
            try {
                ByteArrayOutputStream output = new ByteArrayOutputStream();
                InputStream input = exchange.getRequestBody();
                byte[] buffer = new byte[1024];
                int count;
                while ((count = input.read(buffer)) != -1) output.write(buffer, 0, count);
                byte[] bytes = output.toByteArray();
                String appId = exchange.getRequestHeaders().getFirst("x-app-id");
                String timestamp = exchange.getRequestHeaders().getFirst("x-timestamp");
                String nonce = exchange.getRequestHeaders().getFirst("x-nonce");
                assertEquals("110006", appId);
                assertEquals(SdkSigner.sign("secret", "POST", "/prefix/api/service/subscribe/test", appId, timestamp, nonce, bytes),
                        exchange.getRequestHeaders().getFirst("x-signature"));
                Map<?, ?> parsed = SdkJson.parseMap(new String(bytes, StandardCharsets.UTF_8));
                assertEquals("template", parsed.get("templateId"));
                assertEquals("user", parsed.get("snOpenId"));
                assertEquals("legacy-sign", parsed.get("sign"));
                assertEquals("礼物", ((Map<?, ?>) ((Map<?, ?>) parsed.get("content")).get("thing1")).get("value"));
                assertEquals("wx-user", ((Map<?, ?>) parsed.get("extend")).get("xyxOpenId"));
            } catch (Throwable error) {
                failure.set(error);
            }
            byte[] response = "{\"code\":0,\"data\":true}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            Map<String, Object> body = new LinkedHashMap<>();
            body.put("templateId", "template");
            body.put("snOpenId", "user");
            Map<String, Object> value = new LinkedHashMap<>();
            value.put("value", "礼物");
            Map<String, Object> content = new LinkedHashMap<>();
            content.put("thing1", value);
            body.put("content", content);
            Map<String, Object> extend = new LinkedHashMap<>();
            extend.put("xyxOpenId", "wx-user");
            extend.put("gamePackageId", 123);
            body.put("extend", extend);
            body.put("sign", "legacy-sign");
            new SdkClient("http://127.0.0.1:" + server.getAddress().getPort() + "/prefix", "secret", "test")
                    .sendSubscribe("110006", body);
            if (failure.get() != null) throw new AssertionError(failure.get());
        } finally {
            server.stop(0);
        }
    }

    @Test
    public void rejectsUnconfirmedResponse() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", exchange -> {
            byte[] response = "{\"code\":0,\"data\":false}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "secret", "test")
                    .sendSubscribe("110006", new LinkedHashMap<String, Object>());
            fail("expected unconfirmed response");
        } catch (SdkException expected) {
            assertEquals(SdkException.Category.INVALID_RESPONSE, expected.getCategory());
        } finally {
            server.stop(0);
        }
    }
}
