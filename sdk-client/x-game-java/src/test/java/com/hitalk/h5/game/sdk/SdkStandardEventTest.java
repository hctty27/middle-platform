package com.hitalk.h5.game.sdk;

import com.sun.net.httpserver.HttpServer;
import org.junit.Test;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CopyOnWriteArrayList;

import static org.junit.Assert.*;

public class SdkStandardEventTest {
    private static SdkRole sampleRole() {
        return SdkRole.builder("open-1", "1001", "玩家一", "2", "二区")
                .ip("127.0.0.1")
                .professionId("3")
                .roleLevel(12)
                .vipLevel(2)
                .reincarnationLevel(1)
                .rechargeTotalCent(6400L)
                .build();
    }

    @Test
    public void buildsAllRoleAndServerEventSchemas() {
        SdkRole base = SdkRole.builder("open-1", "1001", "玩家一", "2", "二区").build();
        SdkEvent create = SdkEvent.roleCreate(base, 1793700000100L);
        assertEquals("role_create", create.getName());
        assertEquals(1793700000100L, create.getEventTimeMs());
        @SuppressWarnings("unchecked")
        Map<String, Object> createRole = (Map<String, Object>) create.getExt().get("role");
        assertEquals(1, createRole.get("role_level"));
        assertFalse(createRole.containsKey("ip"));
        assertFalse(createRole.containsKey("profession_id"));

        SdkRole detailed = sampleRole();
        SdkFamily family = SdkFamily.ofNullable(88, "青云宗");
        assertNotNull(family);
        assertNull(SdkFamily.ofNullable(0, "青云宗"));
        assertNull(SdkFamily.ofNullable(88, " "));

        SdkEvent effective = SdkEvent.roleCreateEffective(detailed, 1L, 1793700000200L);
        assertEquals("role_create_effective", effective.getName());
        assertEquals(1L, effective.getExt().get("effective_value"));

        SdkEvent activeNoFamily = SdkEvent.roleActive(detailed, 120L, 1793700000300L, null);
        assertEquals("role_active", activeNoFamily.getName());
        assertEquals(120L, activeNoFamily.getExt().get("active_value"));
        assertFalse(activeNoFamily.getExt().containsKey("family"));

        SdkEvent activeWithFamily = SdkEvent.roleActive(detailed, 150L, 1793700000400L, family);
        assertTrue(activeWithFamily.getExt().containsKey("family"));

        SdkEvent login = SdkEvent.roleLogin(detailed, 1793700000500L, family);
        assertEquals("role_login", login.getName());
        assertTrue(login.getExt().containsKey("family"));

        SdkEvent offline = SdkEvent.roleOffline(detailed, 1793700000500L, 1793700000900L, family);
        assertEquals("role_offline", offline.getName());
        assertEquals(1793700000500L, offline.getExt().get("login_at_ms"));
        assertEquals(1793700000900L, offline.getEventTimeMs());

        SdkEvent levelUpMinimal = SdkEvent.roleLevelUp(detailed, 1793700000950L);
        assertEquals("role_level_up", levelUpMinimal.getName());
        assertFalse(levelUpMinimal.isChatTraffic());
        assertEquals(1793700000950L, levelUpMinimal.getEventTimeMs());
        assertFalse(levelUpMinimal.getExt().containsKey("previous_level"));
        @SuppressWarnings("unchecked")
        Map<String, Object> levelUpRole = (Map<String, Object>) levelUpMinimal.getExt().get("role");
        assertEquals(12, levelUpRole.get("role_level"));

        SdkEvent levelUpWithPrev = SdkEvent.roleLevelUp(detailed, 11, 1793700000960L);
        assertEquals("role_level_up", levelUpWithPrev.getName());
        assertFalse(levelUpWithPrev.isChatTraffic());
        assertEquals(11, levelUpWithPrev.getExt().get("previous_level"));

        SdkEvent localChat = SdkEvent.localChat(detailed, "hello", 1793700001000L);
        assertEquals("role_chat", localChat.getName());
        assertTrue(localChat.isChatTraffic());
        assertEquals("local", localChat.getExt().get("chat_type"));

        SdkEvent familyChat = SdkEvent.familyChat(detailed, family, "hi", 1793700001100L);
        assertEquals("family", familyChat.getExt().get("chat_type"));
        assertTrue(familyChat.getExt().containsKey("family"));

        SdkRole recipient = SdkRole.builder("open-2", "1002", "玩家二", "3", "三区").build();
        SdkEvent privateChat = SdkEvent.privateChat(detailed, recipient, "dm", 1793700001200L);
        assertEquals("private", privateChat.getExt().get("chat_type"));
        assertTrue(privateChat.getExt().containsKey("recipient"));

        SdkEvent serverOpen = SdkEvent.serverOpen(7, " 七区 ", true, 1793700001300L);
        assertEquals("server_open", serverOpen.getName());
        assertFalse(serverOpen.isChatTraffic());
        assertEquals("7", serverOpen.getExt().get("server_id"));
        assertEquals("七区", serverOpen.getExt().get("server_name"));
        assertEquals(1, serverOpen.getExt().get("server_open_type"));

        SdkEvent serverOnlineMinimal = SdkEvent.serverOnline(7, " 七区 ", 128L, 1793700001400L);
        assertEquals("server_online", serverOnlineMinimal.getName());
        assertFalse(serverOnlineMinimal.isChatTraffic());
        assertEquals(1793700001400L, serverOnlineMinimal.getEventTimeMs());
        assertEquals("7", serverOnlineMinimal.getExt().get("server_id"));
        assertEquals("七区", serverOnlineMinimal.getExt().get("server_name"));
        assertEquals(128L, serverOnlineMinimal.getExt().get("online_count"));
        assertFalse(serverOnlineMinimal.getExt().containsKey("ios_online_count"));
        assertFalse(serverOnlineMinimal.getExt().containsKey("android_online_count"));
        assertFalse(serverOnlineMinimal.getExt().containsKey("pc_online_count"));
        assertFalse(serverOnlineMinimal.getExt().containsKey("h5_online_count"));
        assertFalse(serverOnlineMinimal.getExt().containsKey("other_online_count"));

        SdkEvent serverOnlineTerminal = SdkEvent.serverOnline(7, "七区", 10L, 1793700001500L, 0L, 4L, 2L, null, 4L);
        assertEquals(0L, serverOnlineTerminal.getExt().get("ios_online_count"));
        assertEquals(4L, serverOnlineTerminal.getExt().get("android_online_count"));
        assertEquals(2L, serverOnlineTerminal.getExt().get("pc_online_count"));
        assertFalse(serverOnlineTerminal.getExt().containsKey("h5_online_count"));
        assertEquals(4L, serverOnlineTerminal.getExt().get("other_online_count"));
    }

    @Test
    public void rejectsInvalidRoleFamilyAndEventInputs() {
        try {
            SdkRole.builder("open-1", "1001", " ", "2", "二区").build();
            fail("expected blank role name rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkFamily.of("0", "  ");
            fail("expected blank family rejection");
        } catch (IllegalArgumentException expected) {
        }
        SdkRole incompleteChatSender = SdkRole.builder("open-1", "1001", "玩家一", "2", "二区")
                .roleLevel(-1)
                .vipLevel(1)
                .build();
        try {
            SdkEvent.localChat(incompleteChatSender, "msg", 1000L);
            fail("expected missing role_level rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.roleOffline(sampleRole(), 2000L, 1999L, null);
            fail("expected offline before login rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.roleLevelUp(null, 1000L);
            fail("expected null role rejection");
        } catch (IllegalArgumentException expected) {
        }
        SdkRole roleWithoutLevel = SdkRole.builder("open-1", "1001", "玩家一", "2", "二区").build();
        try {
            SdkEvent.roleLevelUp(roleWithoutLevel, 1000L);
            fail("expected missing role_level rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.roleLevelUp(sampleRole(), -1, 1000L);
            fail("expected negative previous_level rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.roleLevelUp(sampleRole(), 1, 0L);
            fail("expected non-positive levelUpAtMs rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOpen(1, String.join("", Collections.nCopies(257, "a")), false, 1000L);
            fail("expected oversized server name rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOnline(1, "一区", -1L, 1000L);
            fail("expected negative online_count rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOnline(1, "一区", 1L, 1000L, null, null, -1L, null, null);
            fail("expected negative terminal count rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOnline(0, "一区", 1L, 1000L);
            fail("expected invalid serverId rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOnline(1, "  ", 1L, 1000L);
            fail("expected blank serverName rejection");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkEvent.serverOnline(1, "一区", 1L, 0L);
            fail("expected non-positive reportAtMs rejection");
        } catch (IllegalArgumentException expected) {
        }
    }

    @Test
    public void postsSignedTypedRoleAndServerEventsOverHttp() throws Exception {
        List<String> eventBodies = new CopyOnWriteArrayList<>();
        List<String> serverBodies = new CopyOnWriteArrayList<>();
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        server.createContext("/api/service/events/test", exchange -> {
            byte[] body = readAll(exchange.getRequestBody());
            String appId = exchange.getRequestHeaders().getFirst("x-app-id");
            String timestamp = exchange.getRequestHeaders().getFirst("x-timestamp");
            String nonce = exchange.getRequestHeaders().getFirst("x-nonce");
            String sig = exchange.getRequestHeaders().getFirst("x-signature");
            assertEquals(SdkSigner.sign("secret", "POST", "/api/service/events/test", appId, timestamp, nonce, body), sig);
            eventBodies.add(new String(body, StandardCharsets.UTF_8));
            byte[] resp = "{\"code\":0,\"data\":true}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, resp.length);
            exchange.getResponseBody().write(resp);
            exchange.close();
        });
        server.createContext("/api/service/events/server", exchange -> {
            byte[] body = readAll(exchange.getRequestBody());
            String timestamp = exchange.getRequestHeaders().getFirst("x-timestamp");
            String nonce = exchange.getRequestHeaders().getFirst("x-nonce");
            String sig = exchange.getRequestHeaders().getFirst("x-signature");
            assertEquals(SdkSigner.signGameBody("secret", "POST", "/api/service/events/server", timestamp, nonce, body), sig);
            serverBodies.add(new String(body, StandardCharsets.UTF_8));
            byte[] resp = "{\"code\":0,\"data\":{\"env\":\"test\",\"total\":1,\"success\":1,\"failed\":0,\"skipped\":0}}".getBytes(StandardCharsets.UTF_8);
            exchange.sendResponseHeaders(200, resp.length);
            exchange.getResponseBody().write(resp);
            exchange.close();
        });
        server.start();
        try {
            SdkClient client = SdkClient.getOrCreate("http://127.0.0.1:" + server.getAddress().getPort(), "secret", SdkEnv.TEST);
            SdkRole role = sampleRole();
            client.reportEvent("app001", SdkEvent.roleCreateEffective(role, 1L, 1793700000123L));
            client.reportEvent("app001", SdkEvent.roleActive(role, 80L, 1793700000456L, SdkFamily.ofNullable(9, "星辰")));
            client.reportEvent("app001", SdkEvent.roleLevelUp(role, 11, 1793700000600L));
            client.reportEvent("app001", SdkEvent.roleStagePass(role, "100105", "第一章-第5关", "100104", 1793700000650L));
            Map<String, Object> serverResp = client.reportServerEvent("xl", "cn", "s1",
                    SdkEvent.serverOpen(1, "一区", false, 1793700000789L));

            assertEquals(4, eventBodies.size());
            Map<?, ?> first = SdkJson.parseMap(eventBodies.get(0));
            assertEquals("role_create_effective", first.get("event"));
            assertTrue(((Map<?, ?>) first.get("ext")).get("effective_value") instanceof Number);

            Map<?, ?> second = SdkJson.parseMap(eventBodies.get(1));
            assertEquals("role_active", second.get("event"));
            assertTrue(((Map<?, ?>) second.get("ext")).get("active_value") instanceof Number);

            Map<?, ?> third = SdkJson.parseMap(eventBodies.get(2));
            assertEquals("role_level_up", third.get("event"));
            assertEquals(11, ((Number) ((Map<?, ?>) third.get("ext")).get("previous_level")).intValue());
            assertEquals(12, ((Number) ((Map<?, ?>) ((Map<?, ?>) third.get("ext")).get("role")).get("role_level")).intValue());

            Map<?, ?> fourth = SdkJson.parseMap(eventBodies.get(3));
            assertEquals("role_stage_pass", fourth.get("event"));
            Map<?, ?> stageExt = (Map<?, ?>) fourth.get("ext");
            assertEquals("100105", stageExt.get("stage_id"));
            assertEquals("第一章-第5关", stageExt.get("stage_name"));
            assertEquals("100104", stageExt.get("previous_stage_id"));

            SdkEvent minimalStage = SdkEvent.roleStagePass(role, "100106", 1793700000660L);
            assertEquals("100106", minimalStage.getExt().get("stage_id"));
            assertFalse(minimalStage.getExt().containsKey("stage_name"));
            assertFalse(minimalStage.getExt().containsKey("previous_stage_id"));
            for (String[] bad : new String[][]{
                    {null, null, null},
                    {"  ", null, null},
                    {"100106", " ", null},
                    {"100106", null, ""}
            }) {
                try {
                    SdkEvent.roleStagePass(role, bad[0], bad[1], bad[2], 1793700000660L);
                    fail("expected IllegalArgumentException for roleStagePass");
                } catch (IllegalArgumentException expected) {
                }
            }

            assertEquals(1, serverBodies.size());
            assertEquals(1, ((Number) serverResp.get("success")).intValue());
        } finally {
            server.stop(0);
        }
    }

    private static byte[] readAll(InputStream input) throws java.io.IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] buf = new byte[1024];
        for (int n; (n = input.read(buf)) != -1;) {
            out.write(buf, 0, n);
        }
        return out.toByteArray();
    }
}