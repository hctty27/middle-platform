package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.io.IOException;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.Assert.*;

public class SdkErrorTest {
    @Test
    public void reportsHttpStatusSafeCodeRequestIdAndSanitizedServerMessage() throws Exception {
        HttpServer server = server(401, "{\"code\":401,\"message\":\"请求签名\\n不匹配\\t请检查\"}", "req-401");
        try {
            client(server).post("/api/test", "110006", Collections.singletonMap("data", "secret player-data"));
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.HTTP, 401, 401L);
            assertEquals("req-401", e.getRequestId());
            assertEquals("请求签名 不匹配 请检查", e.getServerMessage());
            assertTrue(e.getMessage().contains("请求签名 不匹配 请检查"));
            assertTrue(e.getMessage().contains("requestId=req-401"));
            assertEquals("category=HTTP httpStatus=401 businessCode=401 requestId=req-401 msg=请求签名 不匹配 请检查", e.toLogFields());
        } finally {
            server.stop(0);
        }

        // Non-JSON raw responses and oversized bodies must never leak into exception text.
        assertFailure(500, "secret player-data", SdkException.Category.HTTP, 500, null);
        assertFailure(503, "", SdkException.Category.HTTP, 503, null);
        assertFailure(500, String.join("", Collections.nCopies(70000, "x")), SdkException.Category.HTTP, 500, null);

        // Long JSON message is capped at 160 chars + "...", invalid request IDs are ignored.
        assertNull(SdkHttp.sanitizeRequestId("bad\nreq-id"));
        String longMsg = String.join("", Collections.nCopies(200, "a"));
        HttpServer longServer = server(400, "{\"code\":400,\"message\":\"" + longMsg + "\"}", "bad req/id");
        try {
            client(longServer).post("/api/test", "110006", Collections.emptyMap());
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.HTTP, 400, 400L);
            assertNull(e.getRequestId());
            assertNotNull(e.getServerMessage());
            assertEquals(163, e.getServerMessage().length());
            assertTrue(e.getServerMessage().endsWith("..."));
        } finally {
            longServer.stop(0);
        }
    }

    @Test
    public void distinguishesBusinessAndInvalidResponses() throws Exception {
        HttpServer server = server(200, "{\"code\":321,\"message\":\"业务校验未通过\"}", "req-biz");
        try {
            client(server).post("/api/test", "110006", Collections.singletonMap("data", "secret player-data"));
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.BUSINESS, 200, 321L);
            assertEquals("req-biz", e.getRequestId());
            assertEquals("业务校验未通过", e.getServerMessage());
        } finally {
            server.stop(0);
        }

        assertFailure(200, "not json secret player-data", SdkException.Category.INVALID_RESPONSE, null, null);
        assertFailure(200, "{\"code\":\"0\"}", SdkException.Category.INVALID_RESPONSE, null, null);
        assertFailure(200, String.join("", Collections.nCopies(70000, "x")), SdkException.Category.INVALID_RESPONSE, null, null);
    }

    @Test
    public void distinguishesUnconfirmedOrderReasons() throws Exception {
        assertUnconfirmed("{\"code\":0}", SdkException.OrderConfirmationReason.INVALID_DATA);
        assertUnconfirmed("{\"code\":0,\"data\":true}", SdkException.OrderConfirmationReason.INVALID_DATA);
        assertUnconfirmed("{\"code\":0,\"data\":{\"game_order_id\":\"secret player-data\",\"registration_status\":\"REGISTERED\"}}",
                SdkException.OrderConfirmationReason.ORDER_ID_MISMATCH);
        assertUnconfirmed("{\"code\":0,\"data\":{\"game_order_id\":\"G100\",\"registration_status\":\"secret player-data\"}}",
                SdkException.OrderConfirmationReason.STATUS_NOT_REGISTERED);
    }

    private static void assertUnconfirmed(String body, SdkException.OrderConfirmationReason reason) throws Exception {
        HttpServer server = server(200, body, "req-order-1");
        try {
            client(server).registerOrder("110006", "G100", 600, "secret player-data");
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.ORDER_NOT_CONFIRMED, 200, 0L);
            assertEquals(reason, e.getOrderConfirmationReason());
            assertEquals("req-order-1", e.getRequestId());
        } finally { server.stop(0); }
    }

    @Test
    public void reportsNetworkFailures() throws Exception {
        HttpServer server = server(200, "{}", null);
        SdkClient client = client(server);
        server.stop(0);
        try {
            client.post("/api/test", "110006", Collections.emptyMap());
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.NETWORK, null, null);
            assertNotNull(e.getCauseType());
        }
    }

    @Test
    public void reportsTimeoutWithoutResponseDetails() throws Exception {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        CountDownLatch release = new CountDownLatch(1);
        server.createContext("/api/test", exchange -> {
            try { release.await(7, TimeUnit.SECONDS); }
            catch (InterruptedException e) { Thread.currentThread().interrupt(); }
            finally { exchange.close(); }
        });
        server.start();
        try {
            client(server).post("/api/test", "110006", Collections.emptyMap());
            fail("expected timeout");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.TIMEOUT, null, null);
            assertNotNull(e.getCauseType());
        } finally {
            release.countDown();
            server.stop(0);
        }
    }

    @Test
    public void doesNotFollowRedirectOrRetryUnavailableResponse() throws Exception {
        for (int status : new int[]{302, 503}) {
            AtomicInteger requests = new AtomicInteger();
            HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
            server.createContext("/", exchange -> {
                requests.incrementAndGet();
                exchange.getRequestBody().close();
                exchange.getResponseHeaders().add("Location", "/redirected");
                exchange.getResponseHeaders().add("Retry-After", "0");
                exchange.sendResponseHeaders(status, -1);
                exchange.close();
            });
            server.start();
            try {
                client(server).post("/api/test", "110006", Collections.emptyMap());
                fail("expected failure");
            } catch (SdkException e) {
                assertSafe(e, SdkException.Category.HTTP, status, null);
                assertEquals(1, requests.get());
            } finally {
                server.stop(0);
            }
        }
    }

    @Test
    public void doesNotRetryWhenConnectionClosesWithoutResponse() throws Exception {
        AtomicInteger requests = new AtomicInteger();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/test", exchange -> {
            requests.incrementAndGet();
            exchange.getRequestBody().close();
            exchange.close();
        });
        server.start();
        try {
            client(server).post("/api/test", "110006", Collections.emptyMap());
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, SdkException.Category.NETWORK, null, null);
            assertNotNull(e.getCauseType());
            assertEquals(1, requests.get());
        } finally {
            server.stop(0);
        }
    }

    private static void assertFailure(int status, String body, SdkException.Category category, Integer http, Long code) throws Exception {
        HttpServer server = server(status, body, null);
        try {
            client(server).post("/api/test", "110006", Collections.singletonMap("data", "secret player-data"));
            fail("expected failure");
        } catch (SdkException e) {
            assertSafe(e, category, http, code);
            assertNull(e.getServerMessage());
        } finally { server.stop(0); }
    }

    private static void assertSafe(SdkException e, SdkException.Category category, Integer http, Long code) {
        assertEquals(category, e.getCategory());
        assertEquals(http, e.getHttpStatus());
        assertEquals(code, e.getBusinessCode());
        assertFalse(e.getMessage().contains("secret"));
        assertFalse(e.getMessage().contains("player-data"));
        assertNull(e.getCause());
        assertTrue(e instanceof IOException);
    }

    private static HttpServer server(int status, String body, String requestId) throws IOException {
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/test", exchange -> {
            if (requestId != null) {
                exchange.getResponseHeaders().add("X-Request-ID", requestId);
            }
            byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, bytes.length);
            exchange.getResponseBody().write(bytes);
            exchange.close();
        });
        server.createContext("/api/core/orders/test/110006", exchange -> {
            if (requestId != null) {
                exchange.getResponseHeaders().add("X-Request-ID", requestId);
            }
            byte[] bytes = body.getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status, bytes.length);
            exchange.getResponseBody().write(bytes);
            exchange.close();
        });
        server.start();
        return server;
    }

    private static SdkClient client(HttpServer server) {
        return new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "secret", "test");
    }
}
