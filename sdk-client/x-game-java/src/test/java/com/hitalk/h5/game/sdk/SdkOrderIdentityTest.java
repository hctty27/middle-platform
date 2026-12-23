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
            Map<String, Object> body = SdkJson.parseMap(new String(out.toByteArray(), StandardCharsets.UTF_8)); received.set(body);
            byte[] response = ("{\"code\":0,\"data\":{\"game_order_id\":\"" + body.get("game_order_id") + "\",\"registration_status\":\"REGISTERED\"}}").getBytes(StandardCharsets.UTF_8);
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

            client.registerOrder("110006", "G101", 600, attach, new SdkClient.OrderIdentity("open-1", "role-1", "s1"));
            assertEquals("open-1", received.get().get("open_id"));
            assertEquals("role-1", received.get().get("role_id"));
            assertEquals("s1", received.get().get("original_server_id"));
            assertFalse(received.get().containsKey("current_server_id"));
            assertFalse(received.get().containsKey("user_id"));
            assertFalse(received.get().containsKey("area_id"));

            client.registerOrder("110006", "G102", 600, attach, new SdkClient.OrderIdentity("open-1", "role-1", "s1", "s2"));
            assertEquals("open-1", received.get().get("open_id"));
            assertEquals("role-1", received.get().get("role_id"));
            assertEquals("s1", received.get().get("original_server_id"));
            assertEquals("s2", received.get().get("current_server_id"));
            assertFalse(received.get().containsKey("product_id"));
            assertFalse(received.get().containsKey("product_name"));

            SdkClient.OrderIdentity identity = new SdkClient.OrderIdentity("open-1", "role-1", "s1", "s2");
            client.registerOrder("110006", "G103", 600, attach, identity,
                    new SdkClient.OrderProduct("pkg_128", "月卡 30元"));
            assertEquals("pkg_128", received.get().get("product_id"));
            assertEquals("月卡 30元", received.get().get("product_name"));

            client.registerOrder("110006", "G104", 600, attach, identity,
                    new SdkClient.OrderProduct("pkg_128", null));
            assertEquals("pkg_128", received.get().get("product_id"));
            assertFalse(received.get().containsKey("product_name"));

            client.registerOrder("110006", "G105", 600, attach, identity,
                    new SdkClient.OrderProduct(null, "月卡礼包"));
            assertFalse(received.get().containsKey("product_id"));
            assertEquals("月卡礼包", received.get().get("product_name"));

            client.registerOrder("110006", "G106", 600, attach, identity, null);
            assertFalse(received.get().containsKey("product_id"));
            assertFalse(received.get().containsKey("product_name"));

            client.registerOrder("110006", "G107", 600, attach, identity,
                    new SdkClient.OrderProduct(null, null));
            assertFalse(received.get().containsKey("product_id"));
            assertFalse(received.get().containsKey("product_name"));

            try {
                client.registerOrder("110006", "G108", 600, attach, null,
                        new SdkClient.OrderProduct("pkg_128", "月卡"));
                fail("expected IllegalArgumentException for null identity");
            } catch (IllegalArgumentException expected) {
            }

            client.registerOrder("110006", "G109", 600, attach, identity,
                    new SdkClient.OrderProduct("", "  月卡\n礼包 "));
            assertFalse(received.get().containsKey("product_id"));
            assertEquals("  月卡\n礼包 ", received.get().get("product_name"));

            for (String[] bad : new String[][]{
                    {"", "r1", "s1", null},
                    {" o1", "r1", "s1", null},
                    {"o1", " ", "s1", null},
                    {"o1", "r1", null, null},
                    {"o1", "r1", "s1", ""},
                    {"o1", "r1", "s1", "s2\n"}
            }) {
                try {
                    new SdkClient.OrderIdentity(bad[0], bad[1], bad[2], bad[3]);
                    fail("expected IllegalArgumentException for canonical identity");
                } catch (IllegalArgumentException expected) {
                }
            }
        } finally {
            server.stop(0);
        }
    }
}
