package com.hitalk.h5.game.sdk;

import java.util.LinkedHashMap;
import java.util.Map;

/** 不可变帮派/家族信息。 */
public final class SdkFamily {
    private final String familyId;
    private final String familyName;

    private SdkFamily(String familyId, String familyName) {
        if (!hasText(familyId) || !hasText(familyName)) {
            throw new IllegalArgumentException("家族参数不合法");
        }
        this.familyId = familyId;
        this.familyName = familyName;
    }

    public static SdkFamily of(String familyId, String familyName) {
        return new SdkFamily(familyId, familyName);
    }

    public static SdkFamily ofNullable(int familyId, String familyName) {
        if (familyId <= 0 || !hasText(familyName)) {
            return null;
        }
        return new SdkFamily(String.valueOf(familyId), familyName);
    }

    private static boolean hasText(String value) {
        return value != null && !value.trim().isEmpty();
    }

    Map<String, Object> toMap() {
        Map<String, Object> map = new LinkedHashMap<>();
        map.put("family_id", familyId);
        map.put("family_name", familyName);
        return map;
    }
}