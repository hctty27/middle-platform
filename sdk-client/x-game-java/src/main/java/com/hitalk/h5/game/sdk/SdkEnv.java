package com.hitalk.h5.game.sdk;

/** 中台 SDK 运行环境。 */
public enum SdkEnv {
    PROD("prod"),
    TEST("test");

    private final String value;

    SdkEnv(String value) {
        this.value = value;
    }

    public String value() {
        return value;
    }

    /** 严格匹配环境标识，不做静默裁剪或回退。 */
    public static SdkEnv from(String value) {
        if (value == null) {
            throw new IllegalArgumentException("SDK环境配置不能为空");
        }
        for (SdkEnv env : values()) {
            if (env.value.equals(value)) {
                return env;
            }
        }
        throw new IllegalArgumentException("SDK环境配置不合法: [" + value + "]");
    }
}
