package com.hitalk.h5.game.sdk;

import java.util.LinkedHashMap;
import java.util.Map;

/** 不可变角色上下文，用于构建标准化游戏事件。 */
public final class SdkRole {
    private final String openId;
    private final String roleId;
    private final String roleName;
    private final String originalServerId;
    private final String originalServerName;
    private final String ip;
    private final String professionId;
    private final Integer roleLevel;
    private final Integer vipLevel;
    private final Integer reincarnationLevel;
    private final Long rechargeTotalCent;

    private SdkRole(Builder builder) {
        if (!hasText(builder.openId)
                || !hasText(builder.roleId)
                || !hasText(builder.roleName)
                || !hasText(builder.originalServerId)
                || !hasText(builder.originalServerName)) {
            throw new IllegalArgumentException("角色身份参数不合法");
        }
        this.openId = builder.openId;
        this.roleId = builder.roleId;
        this.roleName = builder.roleName;
        this.originalServerId = builder.originalServerId;
        this.originalServerName = builder.originalServerName;
        this.ip = hasText(builder.ip) ? builder.ip : null;
        this.professionId = hasText(builder.professionId) ? builder.professionId : null;
        this.roleLevel = builder.roleLevel;
        this.vipLevel = builder.vipLevel;
        this.reincarnationLevel = builder.reincarnationLevel;
        this.rechargeTotalCent = builder.rechargeTotalCent;
    }

    public static Builder builder(String openId, String roleId, String roleName,
                                  String originalServerId, String originalServerName) {
        return new Builder(openId, roleId, roleName, originalServerId, originalServerName);
    }

    private static boolean hasText(String value) {
        return value != null && !value.trim().isEmpty();
    }

    Integer getRoleLevel() {
        return roleLevel;
    }

    Integer getVipLevel() {
        return vipLevel;
    }

    Map<String, Object> toMap() {
        Map<String, Object> map = new LinkedHashMap<>();
        map.put("open_id", openId);
        map.put("role_id", roleId);
        map.put("role_name", roleName);
        map.put("original_server_id", originalServerId);
        map.put("original_server_name", originalServerName);
        if (ip != null) {
            map.put("ip", ip);
        }
        if (professionId != null) {
            map.put("profession_id", professionId);
        }
        if (roleLevel != null) {
            map.put("role_level", roleLevel);
        }
        if (vipLevel != null) {
            map.put("vip_level", vipLevel);
        }
        if (reincarnationLevel != null) {
            map.put("reincarnation_level", reincarnationLevel);
        }
        if (rechargeTotalCent != null) {
            map.put("recharge_total_cent", rechargeTotalCent);
        }
        return map;
    }

    public static final class Builder {
        private final String openId;
        private final String roleId;
        private final String roleName;
        private final String originalServerId;
        private final String originalServerName;
        private String ip;
        private String professionId;
        private Integer roleLevel;
        private Integer vipLevel;
        private Integer reincarnationLevel;
        private Long rechargeTotalCent;

        private Builder(String openId, String roleId, String roleName,
                        String originalServerId, String originalServerName) {
            this.openId = openId;
            this.roleId = roleId;
            this.roleName = roleName;
            this.originalServerId = originalServerId;
            this.originalServerName = originalServerName;
        }

        public Builder ip(String ip) {
            this.ip = hasText(ip) ? ip : null;
            return this;
        }

        public Builder professionId(String professionId) {
            this.professionId = hasText(professionId) ? professionId : null;
            return this;
        }

        public Builder roleLevel(int roleLevel) {
            this.roleLevel = roleLevel >= 0 ? roleLevel : null;
            return this;
        }

        public Builder vipLevel(int vipLevel) {
            this.vipLevel = vipLevel >= 0 ? vipLevel : null;
            return this;
        }

        public Builder reincarnationLevel(int reincarnationLevel) {
            this.reincarnationLevel = reincarnationLevel >= 0 ? reincarnationLevel : null;
            return this;
        }

        public Builder rechargeTotalCent(long rechargeTotalCent) {
            this.rechargeTotalCent = rechargeTotalCent >= 0 ? rechargeTotalCent : null;
            return this;
        }

        public SdkRole build() {
            return new SdkRole(this);
        }
    }
}