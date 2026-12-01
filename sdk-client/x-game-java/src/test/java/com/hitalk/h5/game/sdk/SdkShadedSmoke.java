package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;

import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.LinkedHashMap;
import java.util.Map;

public class SdkShadedSmoke {
    public static void main(String[] args) throws Exception {
        if (args.length > 0) {
            String version = (String) Class.forName("com.fasterxml.jackson.core.json.PackageVersion")
                    .getField("VERSION").get(null).toString();
            if (!"2.11.3".equals(version)) throw new AssertionError("unexpected game Jackson: " + version);
            Object mapper = Class.forName("com.fasterxml.jackson.databind.ObjectMapper").newInstance();
            String json = (String) mapper.getClass().getMethod("writeValueAsString", Object.class).invoke(mapper, "game");
            if (!"\"game\"".equals(json)) throw new AssertionError("game Jackson failed");
        } else {
            try {
                Class.forName("com.fasterxml.jackson.databind.ObjectMapper");
                throw new AssertionError("unshaded Jackson unexpectedly available");
            } catch (ClassNotFoundException expected) {
                // SDK 必须在没有游戏 JSON 库的情况下运行。
            }
        }
        for (String name : new String[]{"okhttp3.OkHttpClient", "okio.Buffer", "kotlin.Unit"}) {
            if (args.length > 1) {
                Class.forName(name);
            } else {
                try {
                    Class.forName(name);
                    throw new AssertionError("unshaded dependency unexpectedly available: " + name);
                } catch (ClassNotFoundException expected) {
                    // SDK 的 HTTP 依赖不得暴露原始包名。
                }
            }
        }
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/service/events/test", exchange -> {
            byte[] response = "{\"code\":0,\"data\":true}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, response.length);
            exchange.getResponseBody().write(response);
            exchange.close();
        });
        server.start();
        try {
            SdkClient client = new SdkClient("http://127.0.0.1:" + server.getAddress().getPort(), "secret", "test");
            Map<String, Object> body = new LinkedHashMap<>();
            body.put("event", "login");
            body.put("ext", new LinkedHashMap<>());
            if (!Boolean.TRUE.equals(client.post("/api/service/events/test", "110006", body).get("data"))) {
                throw new AssertionError("unexpected response");
            }
        } finally {
            server.stop(0);
        }
    }
}
