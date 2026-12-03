package com.hitalk.h5.game.sdk;

import org.junit.Test;

import static org.junit.Assert.*;

public class SdkClientCacheTest {
    @Test
    public void cachesClientsByConfigAndSeparatesEnv() {
        SdkClient c1 = SdkClient.getOrCreate("http://127.0.0.1:8080/", "secret", SdkEnv.TEST);
        SdkClient c2 = SdkClient.getOrCreate("http://127.0.0.1:8080", "secret", SdkEnv.TEST);
        SdkClient c3 = SdkClient.getOrCreate("http://127.0.0.1:8080", "secret", SdkEnv.PROD);
        SdkClient c4 = SdkClient.tryGetOrCreate("http://127.0.0.1:8080", "secret", SdkEnv.TEST);

        assertSame(c1, c2);
        assertSame(c1, c4);
        assertNotSame(c1, c3);
        assertEquals(SdkEnv.TEST, c1.getConfig().getEnv());
        assertEquals(SdkEnv.PROD, c3.getConfig().getEnv());
    }

    @Test
    public void tryGetOrCreateReturnsNullOnInvalidConfigAndRejectsInGetOrCreate() {
        assertNull(SdkClient.tryGetOrCreate(null, "secret", SdkEnv.TEST));
        assertNull(SdkClient.tryGetOrCreate("ftp://127.0.0.1", "secret", SdkEnv.TEST));
        assertNull(SdkClient.tryGetOrCreate("http://127.0.0.1:8080", "  ", SdkEnv.PROD));

        try {
            SdkClient.getOrCreate((SdkConfig) null);
            fail("expected null config failure");
        } catch (IllegalArgumentException expected) {
        }
        try {
            SdkClient.getOrCreate("ftp://127.0.0.1", "secret", SdkEnv.TEST);
            fail("expected invalid scheme failure");
        } catch (IllegalArgumentException expected) {
        }
    }

    @Test
    public void validatesAppId() {
        assertTrue(SdkClient.isValidAppId("110006"));
        assertTrue(SdkClient.isValidAppId("app_1.2-beta:3"));
        assertFalse(SdkClient.isValidAppId(null));
        assertFalse(SdkClient.isValidAppId(" "));
        assertFalse(SdkClient.isValidAppId("bad/app"));
    }
}