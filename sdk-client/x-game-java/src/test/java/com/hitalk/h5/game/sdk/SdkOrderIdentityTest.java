package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.Assert.*;

public class SdkOrderIdentityTest {
    @Test
    public void legacyAndIdentityOverloadsSendExpectedFields() throws Exception {
        AtomicReference<Map<String, Object>> received = new AtomicReference<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/", exchange -> {
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            InputStream in = exchange.getRequestBody();
            byte[] buffer = new byte[1024];
            for (int n; (n = in.read(buffer)) != -1;) out.write(buffer, 0, n);
            received.set(SdkJson.parseMap(new String(out.toByteArray(), StandardCharsets.UTF_8)));
            byte[] response = "{\"code\":0,\"data\":{\"game_order_id\":\"G100\",\"registration_status\":\"REGISTERED\"}}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            SdkClient client = new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "secret", "test");
            String attach = "{\"serverId\":\"7\"}";
            client.registerOrder("110006", "G100", 600, attach);
            assertEquals(attach, received.get().get("attach"));
            assertFalse(received.get().containsKey("user_id"));
            assertFalse(received.get().containsKey("area_id"));
            assertFalse(received.get().containsKey("open_id"));
            for (String openId : new String[]{null, "", "  "}) {
                client.registerOrder("110006", "G100", 600, attach, new SdkClient.OrderIdentity(123, 42, openId));
                assertTrue(received.get().get("user_id") instanceof Number);
                assertEquals(123L, ((Number) received.get().get("user_id")).longValue());
                assertTrue(received.get().get("area_id") instanceof Number);
                assertEquals(42, ((Number) received.get().get("area_id")).intValue());
                assertFalse(received.get().containsKey("open_id"));
                assertEquals(attach, received.get().get("attach"));
            }
            client.registerOrder("110006", "G100", 600, attach, new SdkClient.OrderIdentity(123, 42, "open-id"));
            assertEquals("open-id", received.get().get("open_id"));
        } finally {
            server.stop(0);
        }
    }
}
