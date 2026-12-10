package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicReference;

import static org.junit.Assert.*;

public class SdkAsyncTest {
    private static SdkAsync newTestAsync(ThreadPoolExecutor event, ThreadPoolExecutor chat, ThreadPoolExecutor subscribe) {
        return new SdkAsync(event, chat, subscribe);
    }

    @Test
    public void routesRegularAndChatEventsAndRedactsFailures() throws Exception {
        CountDownLatch eventLatch = new CountDownLatch(2);
        List<String> infos = new CopyOnWriteArrayList<>();
        List<String> warns = new CopyOnWriteArrayList<>();
        SdkAsync async = newTestAsync(
                SdkAsync.newExecutor("test-event-", 1, 1, 8),
                SdkAsync.newExecutor("test-chat-", 1, 1, 8),
                SdkAsync.newExecutor("test-sub-", 1, 1, 4));
        async.configureLogging(infos::add, warns::add);

        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/service/events/test", exchange -> {
            byte[] resp = "{\"code\":0,\"data\":true}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, resp.length);
            exchange.getResponseBody().write(resp);
            exchange.close();
            eventLatch.countDown();
        });
        server.createContext("/api/service/events/server", exchange -> {
            byte[] resp = "{\"code\":0,\"data\":{\"env\":\"test\",\"total\":1,\"success\":1,\"failed\":0,\"skipped\":0}}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, resp.length);
            exchange.getResponseBody().write(resp);
            exchange.close();
        });
        server.start();
        try {
            SdkClient okClient = new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "super-secret-value", SdkEnv.TEST);
            SdkRole role = SdkRole.builder("open-1", "1001", "玩家一", "2", "二区")
                    .roleLevel(10)
                    .vipLevel(1)
                    .build();

            async.submitEvent(okClient, "app001", SdkEvent.roleCreate(role, 1793700000100L));
            async.submitEvent(okClient, "app001", SdkEvent.localChat(role, "hi", 1793700000200L));
            assertTrue(eventLatch.await(5, TimeUnit.SECONDS));

            async.submitServerEvent(okClient, "xl", "cn", "s1", SdkEvent.serverOpen(1, "一区", false, 1793700000300L));
            async.submitServerEvent(okClient, "xl", "cn", "s1", SdkEvent.serverOnline(1, "一区", 42L, 1793700000350L));
            async.submitEvent(null, "app001", SdkEvent.roleCreate(role, 1793700000400L));
            assertEquals(1L, async.getSkippedUnconfiguredCount());

            async.shutdown();
            assertEquals(2, infos.size());
            assertTrue(infos.stream().anyMatch(m -> m.contains("server_open事件上报完成") && m.contains("openType=2")));
            assertTrue(infos.stream().anyMatch(m -> m.contains("server_online事件上报完成") && m.contains("onlineCount=42") && !m.contains("openType=")));
            assertTrue(warns.stream().anyMatch(w -> w.contains("未配置中台SDK")));
            assertFalse(String.join("\n", warns).contains("super-secret-value"));
        } finally {
            server.stop(0);
        }
    }

    @Test
    public void handlesQueueRejectionAndRedactedErrorWarning() {
        List<String> warns = new CopyOnWriteArrayList<>();
        ThreadPoolExecutor closed = SdkAsync.newExecutor("closed-event-", 1, 1, 1);
        closed.shutdownNow();
        SdkAsync async = newTestAsync(closed, SdkAsync.newExecutor("c-", 1, 1, 1), SdkAsync.newExecutor("s-", 1, 1, 1));
        async.configureLogging(null, warns::add);
        SdkRole role = SdkRole.builder("open-1", "1001", "玩家一", "2", "二区").build();
        SdkClient unreachable = new SdkClient("http://127.0.0.1:1", "secret-should-not-leak", SdkEnv.TEST);

        async.submitEvent(unreachable, "app001", SdkEvent.roleCreate(role, 1793700000100L));
        assertEquals(1L, async.getDroppedCount());
        assertTrue(warns.get(0).contains("丢弃事件=role_create"));
        async.shutdown();
    }

    @Test
    public void dispatchesSubscribeCallbacksAndValidatesEagerly() throws Exception {
        List<String> warns = new CopyOnWriteArrayList<>();
        SdkAsync async = newTestAsync(
                SdkAsync.newExecutor("e-", 1, 1, 2),
                SdkAsync.newExecutor("c-", 1, 1, 2),
                SdkAsync.newExecutor("s-", 1, 1, 4));
        async.configureLogging(null, warns::add);

        AtomicInteger status = new AtomicInteger(200);
        AtomicReference<String> responseJson = new AtomicReference<>("{\"code\":0,\"data\":true}");
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/service/subscribe/test", exchange -> {
            byte[] resp = responseJson.get().getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(status.get(), resp.length);
            exchange.getResponseBody().write(resp);
            exchange.close();
        });
        server.start();
        try {
            SdkClient client = new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "secret", SdkEnv.TEST);

            try {
                async.submitSubscribe(client, " ", () -> Collections.emptyMap(), null, null);
                fail("expected eager IllegalArgumentException");
            } catch (IllegalArgumentException expected) {
            }

            CountDownLatch okLatch = new CountDownLatch(1);
            async.submitSubscribe(client, "app001", () -> Collections.singletonMap("k", "v"), okLatch::countDown, null);
            assertTrue(okLatch.await(5, TimeUnit.SECONDS));

            responseJson.set("{\"code\":500,\"message\":\"denied\"}");
            CountDownLatch failLatch = new CountDownLatch(1);
            AtomicReference<Exception> captured = new AtomicReference<>();
            async.submitSubscribe(client, "app001", () -> Collections.singletonMap("k", "v"), null, err -> {
                captured.set(err);
                failLatch.countDown();
            });
            assertTrue(failLatch.await(5, TimeUnit.SECONDS));
            assertTrue(captured.get() instanceof SdkException);

            async.shutdown();
            AtomicReference<Exception> rejected = new AtomicReference<>();
            async.submitSubscribe(client, "app001", () -> Collections.emptyMap(), null, rejected::set);
            assertTrue(rejected.get() instanceof RejectedExecutionException);
        } finally {
            server.stop(0);
        }
    }
}