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

public class SdkServerEventTest {
    @Test
    public void signsGameLevelBodyWithoutAppId() {
        String body = "{\"game_code\":\"game001\",\"region_code\":\"region001\",\"server_group_code\":\"group001\",\"event\":\"server_open\",\"event_time_ms\":1793700000123,\"ext\":{\"server_id\":\"1001\",\"server_name\":\"一区\"}}";
        assertEquals("76ad35357b4ff1465de0f639d0c54fa268b58f863ecb2c3dce00d4b6403dd05c",
                SdkSigner.signGameBody("secret", "POST", "/api/service/events/server",
                        "1793700000", "0123456789abcdef", body.getBytes(StandardCharsets.UTF_8)));
    }

    @Test
    public void sendsServerEventAndReturnsPerAppReport() throws Exception {
        AtomicReference<Throwable> failure = new AtomicReference<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/prefix/api/service/events/server", exchange -> {
            try {
                assertEquals("POST", exchange.getRequestMethod());
                assertNull(exchange.getRequestHeaders().getFirst("x-app-id"));
                assertNull(exchange.getRequestHeaders().getFirst("x-game-code"));
                String timestamp = exchange.getRequestHeaders().getFirst("x-timestamp");
                String nonce = exchange.getRequestHeaders().getFirst("x-nonce");
                String signature = exchange.getRequestHeaders().getFirst("x-signature");
                assertNotNull(timestamp);
                assertTrue(SdkValidation.isValidNonce(nonce));

                ByteArrayOutputStream output = new ByteArrayOutputStream();
                InputStream input = exchange.getRequestBody();
                byte[] buffer = new byte[1024];
                int count;
                while ((count = input.read(buffer)) != -1) {
                    output.write(buffer, 0, count);
                }
                byte[] body = output.toByteArray();
                assertEquals(SdkSigner.signGameBody("secret", "POST",
                        "/prefix/api/service/events/server", timestamp, nonce, body), signature);

                Map<?, ?> parsed = SdkJson.parseMap(new String(body, StandardCharsets.UTF_8));
                assertEquals("game001", parsed.get("game_code"));
                assertEquals("region001", parsed.get("region_code"));
                assertEquals("group001", parsed.get("server_group_code"));
                assertEquals("server_open", parsed.get("event"));
                Map<?, ?> ext = (Map<?, ?>) parsed.get("ext");
                assertEquals("1001", ext.get("server_id"));
                assertEquals("一区", ext.get("server_name"));
                assertFalse(ext.containsKey("server_open_type"));
                assertFalse(ext.containsKey("open_at_ms"));
                assertEquals(1793700000123L, ((Number) parsed.get("event_time_ms")).longValue());
            } catch (Throwable error) {
                failure.set(error);
            }
            byte[] response = ("{\"code\":0,\"message\":\"ok\",\"data\":{" +
                    "\"total\":1,\"success\":1,\"failed\":0,\"skipped\":0," +
                    "\"results\":[{\"app_code\":\"app001\",\"status\":\"success\"}]}}")
                    .getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            SdkClient client = new SdkClient(
                    "http://127.0.0.1:" + server.getAddress().getPort() + "/prefix", "secret", "test");
            Map<String, Object> ext = new LinkedHashMap<>();
            ext.put("server_id", "1001");
            ext.put("server_name", "一区");
            

            Map<String, Object> report = client.reportServerEvent(
                    "game001", "region001", "group001", "server_open", 1793700000123L, ext);
            if (failure.get() != null) {
                throw new AssertionError("invalid server event request", failure.get());
            }
            assertEquals(1, ((Number) report.get("total")).intValue());
            assertEquals(1, ((Number) report.get("success")).intValue());
            assertEquals(0, ((Number) report.get("failed")).intValue());
        } finally {
            server.stop(0);
        }
    }

    @Test
    public void rejectsInvalidServerEventArgumentsBeforeSending() throws Exception {
        SdkClient client = new SdkClient("http://127.0.0.1:1", "secret", "test");
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("server_id", "1001");
        ext.put("server_name", "一区");
        ext.put("open_at_ms", 1793700000123L);

        assertInvalid(() -> client.reportServerEvent("", "region001", "group001", "server_open", 1793700000123L, ext));
        assertInvalid(() -> client.reportServerEvent("game001", " region001", "group001", "server_open", 1793700000123L, ext));
        assertInvalid(() -> client.reportServerEvent("game001", "region001", "group001", " ", 1793700000123L, ext));
        assertInvalid(() -> client.reportServerEvent("game001", "region001", "group001", "server_open", 1793700000123L, null));

        Map<String, Object> oversized = new LinkedHashMap<>();
        oversized.put("payload", new String(new char[65536]).replace('\0', 'x'));
        assertInvalid(() -> client.reportServerEvent("game001", "region001", "group001", "server_open", 1793700000123L, oversized));
    }

    private static void assertInvalid(ThrowingCall call) throws Exception {
        try {
            call.run();
            fail("expected invalid server event arguments");
        } catch (IllegalArgumentException expected) {
            assertNotNull(expected.getMessage());
        }
    }

    private interface ThrowingCall {
        void run() throws Exception;
    }
}
