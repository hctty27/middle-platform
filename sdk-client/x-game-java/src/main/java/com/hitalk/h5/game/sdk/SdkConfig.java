package com.hitalk.h5.game.sdk;

import java.util.Objects;

/** 不可变的中台 SDK 客户端配置快照。 */
public final class SdkConfig {
    private final String baseUrl;
    private final String secret;
    private final SdkEnv env;

    private SdkConfig(String baseUrl, String secret, SdkEnv env) {
        this.baseUrl = baseUrl;
        this.secret = secret;
        this.env = env;
    }

    public static SdkConfig of(String baseUrl, String secret, SdkEnv env) {
        if (env == null) {
            throw new IllegalArgumentException("SDK配置不合法");
        }
        String normalizedBaseUrl = SdkValidation.requireBaseUrl(baseUrl);
        String validSecret = SdkValidation.requireSecret(secret);
        return new SdkConfig(normalizedBaseUrl, validSecret, env);
    }

    public static SdkConfig of(String baseUrl, String secret, String env) {
        return of(baseUrl, secret, SdkEnv.from(env));
    }

    public String getBaseUrl() {
        return baseUrl;
    }

    public String getSecret() {
        return secret;
    }

    public SdkEnv getEnv() {
        return env;
    }

    /** 构造中台支付回调通知地址（供客户端下单拉起支付使用）。 */
    public String paymentNotifyUrl(String appId) {
        return baseUrl + "/api/core/pay/notify/" + SdkValidation.requireAppId(appId);
    }

    @Override
    public boolean equals(Object other) {
        if (this == other) {
            return true;
        }
        if (!(other instanceof SdkConfig)) {
            return false;
        }
        SdkConfig that = (SdkConfig) other;
        return baseUrl.equals(that.baseUrl)
                && secret.equals(that.secret)
                && env == that.env;
    }

    @Override
    public int hashCode() {
        return Objects.hash(baseUrl, secret, env);
    }

    @Override
    public String toString() {
        return "SdkConfig{baseUrl='" + baseUrl + "', env=" + env.value() + "}";
    }
}