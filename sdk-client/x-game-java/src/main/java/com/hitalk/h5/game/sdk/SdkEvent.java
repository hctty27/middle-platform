package com.hitalk.h5.game.sdk;

import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/** 标准化游戏/区服上报事件，统一封装协议字段与参数校验。 */
public final class SdkEvent {
    private static final int SERVER_OPEN_TYPE_AUTO = 1;
    private static final int SERVER_OPEN_TYPE_MANUAL = 2;
    private static final int MAX_SERVER_NAME_CHARS = 256;

    private final String name;
    private final long eventTimeMs;
    private final Map<String, Object> ext;
    private final boolean chatTraffic;

    private SdkEvent(String name, long eventTimeMs, Map<String, Object> ext, boolean chatTraffic) {
        this.name = name;
        this.eventTimeMs = eventTimeMs;
        this.ext = Collections.unmodifiableMap(ext);
        this.chatTraffic = chatTraffic;
    }

    public String getName() {
        return name;
    }

    public long getEventTimeMs() {
        return eventTimeMs;
    }

    public Map<String, Object> getExt() {
        return ext;
    }

    boolean isChatTraffic() {
        return chatTraffic;
    }

    public static SdkEvent roleCreate(SdkRole role, long createdAtMs) {
        if (role == null || createdAtMs <= 0) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> roleMap = role.toMap();
        if (!roleMap.containsKey("role_level")) {
            roleMap.put("role_level", 1);
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", roleMap);
        return new SdkEvent("role_create", createdAtMs, ext, false);
    }

    public static SdkEvent roleCreateEffective(SdkRole role, long effectiveValue, long effectiveAtMs) {
        if (role == null || effectiveValue < 0 || effectiveAtMs <= 0) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        ext.put("effective_value", effectiveValue);
        return new SdkEvent("role_create_effective", effectiveAtMs, ext, false);
    }

    public static SdkEvent roleActive(SdkRole role, long activeValue, long activeAtMs, SdkFamily family) {
        if (role == null || activeValue < 0 || activeAtMs <= 0) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        ext.put("active_value", activeValue);
        if (family != null) {
            ext.put("family", family.toMap());
        }
        return new SdkEvent("role_active", activeAtMs, ext, false);
    }

    public static SdkEvent roleLogin(SdkRole role, long loginAtMs, SdkFamily family) {
        if (role == null || loginAtMs <= 0) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        if (family != null) {
            ext.put("family", family.toMap());
        }
        return new SdkEvent("role_login", loginAtMs, ext, false);
    }

    public static SdkEvent roleOffline(SdkRole role, long loginAtMs, long offlineAtMs, SdkFamily family) {
        if (role == null || loginAtMs <= 0 || offlineAtMs < loginAtMs) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        ext.put("login_at_ms", loginAtMs);
        if (family != null) {
            ext.put("family", family.toMap());
        }
        return new SdkEvent("role_offline", offlineAtMs, ext, false);
    }

    public static SdkEvent roleLevelUp(SdkRole role, long levelUpAtMs) {
        return roleLevelUp(role, null, levelUpAtMs);
    }

    public static SdkEvent roleLevelUp(SdkRole role, Integer previousLevel, long levelUpAtMs) {
        if (role == null
                || role.getRoleLevel() == null
                || levelUpAtMs <= 0
                || (previousLevel != null && previousLevel < 0)) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        if (previousLevel != null) {
            ext.put("previous_level", previousLevel);
        }
        return new SdkEvent("role_level_up", levelUpAtMs, ext, false);
    }

    public static SdkEvent roleStagePass(SdkRole role, String stageId, long passAtMs) {
        return roleStagePass(role, stageId, null, null, passAtMs);
    }

    public static SdkEvent roleStagePass(SdkRole role, String stageId, String stageName,
                                         String previousStageId, long passAtMs) {
        if (role == null
                || passAtMs <= 0
                || stageId == null || stageId.trim().isEmpty()
                || (stageName != null && stageName.trim().isEmpty())
                || (previousStageId != null && previousStageId.trim().isEmpty())) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("role", role.toMap());
        ext.put("stage_id", stageId);
        if (stageName != null) {
            ext.put("stage_name", stageName);
        }
        if (previousStageId != null) {
            ext.put("previous_stage_id", previousStageId);
        }
        return new SdkEvent("role_stage_pass", passAtMs, ext, false);
    }

    public static SdkEvent localChat(SdkRole sender, String content, long sentAtMs) {
        requireChatSender(sender, content, sentAtMs);
        Map<String, Object> ext = chatFields("local", content, sender);
        return new SdkEvent("role_chat", sentAtMs, ext, true);
    }

    public static SdkEvent familyChat(SdkRole sender, SdkFamily family, String content, long sentAtMs) {
        requireChatSender(sender, content, sentAtMs);
        if (family == null) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = chatFields("family", content, sender);
        ext.put("family", family.toMap());
        return new SdkEvent("role_chat", sentAtMs, ext, true);
    }

    public static SdkEvent privateChat(SdkRole sender, SdkRole recipient, String content, long sentAtMs) {
        requireChatSender(sender, content, sentAtMs);
        if (recipient == null) {
            throw new IllegalArgumentException("事件参数不合法");
        }
        Map<String, Object> ext = chatFields("private", content, sender);
        ext.put("recipient", recipient.toMap());
        return new SdkEvent("role_chat", sentAtMs, ext, true);
    }

    public static SdkEvent serverOpen(int serverId, String serverName, boolean autoOpen, long openAtMs) {
        String validName = trimCode(serverName, MAX_SERVER_NAME_CHARS);
        if (serverId <= 0 || validName == null || openAtMs <= 0) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("server_id", String.valueOf(serverId));
        ext.put("server_name", validName);
        ext.put("server_open_type", autoOpen ? SERVER_OPEN_TYPE_AUTO : SERVER_OPEN_TYPE_MANUAL);
        return new SdkEvent("server_open", openAtMs, ext, false);
    }

    public static SdkEvent serverOnline(int serverId, String serverName, long onlineCount, long reportAtMs) {
        return serverOnline(serverId, serverName, onlineCount, reportAtMs, null, null, null, null, null);
    }

    public static SdkEvent serverOnline(int serverId, String serverName, long onlineCount, long reportAtMs,
                                        Long iosOnlineCount, Long androidOnlineCount, Long pcOnlineCount,
                                        Long h5OnlineCount, Long otherOnlineCount) {
        String validName = trimCode(serverName, MAX_SERVER_NAME_CHARS);
        if (serverId <= 0 || validName == null || onlineCount < 0 || reportAtMs <= 0) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("server_id", String.valueOf(serverId));
        ext.put("server_name", validName);
        ext.put("online_count", onlineCount);
        putOptionalNonNegative(ext, "ios_online_count", iosOnlineCount);
        putOptionalNonNegative(ext, "android_online_count", androidOnlineCount);
        putOptionalNonNegative(ext, "pc_online_count", pcOnlineCount);
        putOptionalNonNegative(ext, "h5_online_count", h5OnlineCount);
        putOptionalNonNegative(ext, "other_online_count", otherOnlineCount);
        return new SdkEvent("server_online", reportAtMs, ext, false);
    }

    private static void putOptionalNonNegative(Map<String, Object> ext, String key, Long value) {
        if (value == null) {
            return;
        }
        if (value < 0) {
            throw new IllegalArgumentException("区服事件参数不合法");
        }
        ext.put(key, value);
    }

    private static void requireChatSender(SdkRole sender, String content, long sentAtMs) {
        if (sender == null
                || sender.getRoleLevel() == null
                || sender.getVipLevel() == null
                || !hasText(content)
                || sentAtMs <= 0) {
            throw new IllegalArgumentException("事件参数不合法");
        }
    }

    private static Map<String, Object> chatFields(String chatType, String content, SdkRole sender) {
        Map<String, Object> ext = new LinkedHashMap<>();
        ext.put("chat_type", chatType);
        ext.put("content", content);
        ext.put("sender", sender.toMap());
        return ext;
    }

    private static boolean hasText(String value) {
        return value != null && !value.trim().isEmpty();
    }

    static String trimCode(String value, int maxCodePoints) {
        if (value == null) {
            return null;
        }
        String trimmed = value.trim();
        if (trimmed.isEmpty() || trimmed.codePointCount(0, trimmed.length()) > maxCodePoints) {
            return null;
        }
        return trimmed;
    }
}