package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.Map;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.Assert.*;

public class SdkEventTest {
    @Test
    public void sendsSignedEventsAndRequiresConfirmedResponse() throws Exception {
        AtomicReference<Throwable> failure = new AtomicReference<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/prefix/api/service/events/test", exchange -> {
            try {
                ByteArrayOutputStream output = new ByteArrayOutputStream();
                InputStream input = exchange.getRequestBody();
                byte[] buffer = new byte[1024];
                int n;
                while ((n = input.read(buffer)) != -1) output.write(buffer, 0, n);
                byte[] body = output.toByteArray();
                String appId = exchange.getRequestHeaders().getFirst("x-app-id");
                String timestamp = exchange.getRequestHeaders().getFirst("x-timestamp");
                String nonce = exchange.getRequestHeaders().getFirst("x-nonce");
                String signature = exchange.getRequestHeaders().getFirst("x-signature");
                assertEquals("110006", appId);
                assertEquals(SdkSigner.sign("secret", "POST", "/prefix/api/service/events/test", appId, timestamp, nonce, body), signature);
                Map<?, ?> parsed = SdkJson.parseMap(new String(body, StandardCharsets.UTF_8));
                assertTrue(java.util.Arrays.asList("role_create", "login", "offline").contains(parsed.get("event")));
                assertEquals("r1", ((Map<?, ?>) parsed.get("ext")).get("roleId"));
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
            SdkClient client = new SdkClient("http://127.0.0.1:" + server.getAddress().getPort() + "/prefix", "secret", "test");
            for (String event : new String[]{"role_create", "login", "offline"}) {
                client.reportEvent("110006", event, Collections.singletonMap("roleId", "r1"));
                if (failure.get() != null) throw new AssertionError(failure.get());
            }
        } finally {
            server.stop(0);
        }
    }

    @Test
    public void rejectsInvalidEventAndUnconfirmedResponse() throws Exception {
        SdkClient client = new SdkClient("http://127.0.0.1:1", "secret", "test");
        for (String event : new String[]{"", " login", "login ", String.join("", Collections.nCopies(129, "a"))}) {
            try {
                client.reportEvent("110006", event, Collections.emptyMap());
                fail("expected invalid event");
            } catch (IllegalArgumentException expected) { }
        }
        try {
            client.reportEvent("110006", "login", Collections.singletonMap("value", String.join("", Collections.nCopies(65536, "x"))));
            fail("expected oversized event");
        } catch (IllegalArgumentException expected) { }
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
                    .reportEvent("110006", "login", Collections.emptyMap());
            fail("expected unconfirmed response");
        } catch (SdkException expected) {
            assertEquals(SdkException.Category.INVALID_RESPONSE, expected.getCategory());
        } finally {
            server.stop(0);
        }
    }
}
