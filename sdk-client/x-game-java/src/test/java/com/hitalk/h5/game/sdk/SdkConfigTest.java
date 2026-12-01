package com.hitalk.h5.game.sdk;

import org.junit.Test;

import static org.junit.Assert.*;

public class SdkConfigTest {
    @Test
    public void resolvesEnvironmentsStrictly() {
        assertEquals(SdkEnv.PROD, SdkEnv.from("prod"));
        assertEquals(SdkEnv.TEST, SdkEnv.from("test"));
    }

    @Test
    public void rejectsInvalidOrWhitespaceEnvironments() {
        for (String invalid : new String[]{null, "", "review", "production", " test ", "PROD"}) {
            try {
                SdkEnv.from(invalid);
                fail("should reject env: " + invalid);
            } catch (IllegalArgumentException expected) {
                assertNotNull(expected.getMessage());
                if (invalid != null) {
                    assertTrue(expected.getMessage().contains(invalid));
                }
            }
        }
    }

    @Test
    public void rejectsNullBodyWithSpecificMessage() throws Exception {
        SdkClient client = new SdkClient(SdkConfig.of("https://sdk.example.com", "secret", SdkEnv.TEST));
        try {
            client.post("/api/service/events/test", "110006", null);
            fail("null body should be rejected");
        } catch (IllegalArgumentException expected) {
            assertEquals("请求体不合法", expected.getMessage());
        }
    }

    @Test
    public void normalizesBaseUrlAndBuildsPaymentNotifyUrl() {
        SdkConfig first = SdkConfig.of("https://sdk.example.com/prefix///", "secret", SdkEnv.PROD);
        SdkConfig second = SdkConfig.of("https://sdk.example.com/prefix", "secret", "prod");
        assertEquals("https://sdk.example.com/prefix", first.getBaseUrl());
        assertEquals(first, second);
        assertEquals(first.hashCode(), second.hashCode());
        assertEquals("https://sdk.example.com/prefix/api/core/pay/notify/110006",
                first.paymentNotifyUrl("110006"));
        assertEquals("https://sdk.example.com/prefix/api/core/pay/notify/110006",
                new SdkClient(first).paymentNotifyUrl("110006"));
        assertFalse(first.toString().contains("secret"));
    }

    @Test(expected = IllegalArgumentException.class)
    public void rejectsInvalidAppIdWhenBuildingPaymentNotifyUrl() {
        SdkConfig.of("https://sdk.example.com", "secret", SdkEnv.TEST).paymentNotifyUrl("../bad");
    }

    @Test
    public void validatesUrlsSecretsAndAppIdsConsistently() {
        for (String invalidUrl : new String[]{
                "", "ftp://host", "https://u:p@host", "https://host/?q=1", "https://host/#h",
                "https://host/a/../b", "https://host/%2e%2e", "https://host/a%2fb",
                "https://host/a%5cb", "https://host/a/./b", "https://host/.", "https://host/a\\b",
                "https://host/a b"
        }) {
            try {
                SdkConfig.of(invalidUrl, "secret", SdkEnv.TEST);
                fail("should reject baseUrl: " + invalidUrl);
            } catch (IllegalArgumentException expected) {
                assertEquals("sdk_url不合法", expected.getMessage());
            }
        }

        for (String invalidSecret : new String[]{null, "", "   "}) {
            try {
                SdkConfig.of("https://sdk.example.com", invalidSecret, SdkEnv.TEST);
                fail("should reject blank secret");
            } catch (IllegalArgumentException expected) {
                assertEquals("SDK配置不合法", expected.getMessage());
            }
        }

        SdkConfig rawSecret = SdkConfig.of("https://sdk.example.com/prefix/", " raw-secret ", SdkEnv.PROD);
        assertEquals(" raw-secret ", rawSecret.getSecret());
        assertEquals("https://sdk.example.com/prefix/api/core/pay/notify/app.1:2",
                rawSecret.paymentNotifyUrl("app.1:2"));

        for (String invalidAppId : new String[]{"_app", "-app", ".app", "../bad"}) {
            try {
                rawSecret.paymentNotifyUrl(invalidAppId);
                fail("should reject appId: " + invalidAppId);
            } catch (IllegalArgumentException expected) {
                assertEquals("AppID不合法", expected.getMessage());
            }
        }
    }
}