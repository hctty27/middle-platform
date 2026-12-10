package com.hitalk.h5.game.sdk;

import java.util.Map;
import java.util.concurrent.ArrayBlockingQueue;
import java.util.concurrent.RejectedExecutionException;
import java.util.concurrent.ThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Consumer;
import java.util.function.Supplier;

/** SDK 异步分发器：隔离标准事件/聊天/订阅推送线程池，提供限流脱敏日志与统一关闭。 */
final class SdkAsync {
    private static final long WARN_INTERVAL_MS = 10_000L;
    private static final long UNCONFIGURED_WARN_INTERVAL_MS = 60_000L;
    private static final int MAX_SERVER_CODE_CHARS = 128;
    private static final Consumer<String> NOOP_LOGGER = message -> {};
    private static final AtomicInteger WORKER_ID = new AtomicInteger(1);

    static final SdkAsync DEFAULT = new SdkAsync(
            newExecutor("sdk-event-", 2, 4, 1024),
            newExecutor("sdk-chat-", 1, 2, 1024),
            newExecutor("sdk-subscribe-", 1, 2, 512));

    private final ThreadPoolExecutor eventExecutor;
    private final ThreadPoolExecutor chatExecutor;
    private final ThreadPoolExecutor subscribeExecutor;

    private final AtomicLong failed = new AtomicLong();
    private final AtomicLong dropped = new AtomicLong();
    private final AtomicLong skippedUnconfigured = new AtomicLong();

    private final AtomicLong lastUnconfiguredWarnAt = new AtomicLong();
    private final AtomicLong lastDropWarnAt = new AtomicLong();
    private final AtomicLong lastFailureWarnAt = new AtomicLong();

    private volatile Consumer<String> infoLogger = NOOP_LOGGER;
    private volatile Consumer<String> warnLogger = NOOP_LOGGER;

    SdkAsync(ThreadPoolExecutor eventExecutor,
             ThreadPoolExecutor chatExecutor,
             ThreadPoolExecutor subscribeExecutor) {
        this.eventExecutor = eventExecutor;
        this.chatExecutor = chatExecutor;
        this.subscribeExecutor = subscribeExecutor;
    }

    static ThreadPoolExecutor newExecutor(String threadPrefix, int coreThreads, int maxThreads, int capacity) {
        ThreadPoolExecutor executor = new ThreadPoolExecutor(
                coreThreads,
                maxThreads,
                60L,
                TimeUnit.SECONDS,
                new ArrayBlockingQueue<>(capacity),
                runnable -> {
                    Thread thread = new Thread(runnable, threadPrefix + WORKER_ID.getAndIncrement());
                    thread.setDaemon(true);
                    return thread;
                });
        executor.allowCoreThreadTimeOut(true);
        return executor;
    }

    void configureLogging(Consumer<String> infoLogger, Consumer<String> warnLogger) {
        this.infoLogger = infoLogger != null ? infoLogger : NOOP_LOGGER;
        this.warnLogger = warnLogger != null ? warnLogger : NOOP_LOGGER;
    }

    void submitEvent(SdkClient client, String appId, SdkEvent event) {
        if (event == null || !SdkValidation.isValidAppId(appId)) {
            return;
        }
        if (client == null) {
            recordUnconfiguredSkip();
            return;
        }
        ThreadPoolExecutor executor = event.isChatTraffic() ? chatExecutor : eventExecutor;
        enqueue(executor, event.getName(), () -> sendEvent(client, appId, event));
    }

    void submitServerEvent(SdkClient client, String gameCode, String regionCode,
                           String serverGroupCode, SdkEvent event) {
        String validGame = SdkEvent.trimCode(gameCode, MAX_SERVER_CODE_CHARS);
        String validRegion = SdkEvent.trimCode(regionCode, MAX_SERVER_CODE_CHARS);
        String validGroup = SdkEvent.trimCode(serverGroupCode, MAX_SERVER_CODE_CHARS);
        if (validGame == null || validRegion == null || validGroup == null || event == null) {
            return;
        }
        if (client == null) {
            recordUnconfiguredSkip();
            return;
        }
        enqueue(eventExecutor, event.getName(),
                () -> sendServerEvent(client, validGame, validRegion, validGroup, event));
    }

    void submitSubscribe(SdkClient client, String appId, Supplier<? extends Map<String, ?>> bodySupplier,
                         Runnable onSuccess, Consumer<Exception> onFailure) {
        if (client == null) {
            throw new IllegalArgumentException("SDK客户端不能为空");
        }
        String validAppId = SdkValidation.requireAppId(appId);
        if (bodySupplier == null) {
            throw new IllegalArgumentException("订阅消息构造器不能为空");
        }
        try {
            subscribeExecutor.execute(() -> {
                try {
                    Map<String, ?> payload = bodySupplier.get();
                    client.sendSubscribe(validAppId, payload);
                } catch (Exception e) {
                    notifyFailure(onFailure, e);
                    return;
                }
                if (onSuccess != null) {
                    try {
                        onSuccess.run();
                    } catch (RuntimeException callbackError) {
                        warnLogger.accept("[sdk-subscribe] 成功回调执行异常："
                                + callbackError.getClass().getSimpleName());
                    }
                }
            });
        } catch (RejectedExecutionException e) {
            notifyFailure(onFailure, e);
        }
    }

    void shutdown() {
        chatExecutor.shutdown();
        eventExecutor.shutdown();
        subscribeExecutor.shutdown();
        awaitAndDrain(chatExecutor, "[sdk-event] 关闭时丢弃了", "个排队聊天事件", true);
        awaitAndDrain(eventExecutor, "[sdk-event] 关闭时丢弃了", "个排队事件", true);
        awaitAndDrain(subscribeExecutor, "[sdk-subscribe] 关闭时丢弃了", "个待推送订阅任务", false);
    }

    private void awaitAndDrain(ThreadPoolExecutor executor, String prefix, String suffix, boolean countAsDropped) {
        try {
            if (!executor.awaitTermination(2, TimeUnit.SECONDS)) {
                int remaining = executor.shutdownNow().size();
                if (countAsDropped) {
                    dropped.addAndGet(remaining);
                }
                warnLogger.accept(prefix + remaining + suffix);
            }
        } catch (InterruptedException e) {
            executor.shutdownNow();
            Thread.currentThread().interrupt();
        }
    }

    private void notifyFailure(Consumer<Exception> onFailure, Exception error) {
        if (onFailure != null) {
            try {
                onFailure.accept(error);
            } catch (RuntimeException callbackError) {
                warnLogger.accept("[sdk-subscribe] 失败回调执行异常："
                        + callbackError.getClass().getSimpleName());
            }
        }
    }

    private void enqueue(ThreadPoolExecutor executor, String eventName, Runnable task) {
        try {
            executor.execute(task);
        } catch (RejectedExecutionException e) {
            long count = dropped.incrementAndGet();
            if (shouldLog(lastDropWarnAt, WARN_INTERVAL_MS)) {
                warnLogger.accept("[sdk-event] 队列已满或正在关闭，丢弃事件=" + eventName + "，累计丢弃=" + count);
            }
        }
    }

    private void sendEvent(SdkClient client, String appId, SdkEvent event) {
        try {
            client.reportEvent(appId, event);
        } catch (Exception e) {
            recordEventFailure(event.getName(), e);
        }
    }

    private void sendServerEvent(SdkClient client, String gameCode, String regionCode,
                                 String serverGroupCode, SdkEvent event) {
        try {
            Map<String, Object> report = client.reportServerEvent(gameCode, regionCode, serverGroupCode, event);
            StringBuilder detail = new StringBuilder();
            detail.append("[sdk-event] ").append(event.getName())
                    .append("事件上报完成，areaId=").append(event.getExt().get("server_id"));
            if (event.getExt().containsKey("server_open_type")) {
                detail.append("，openType=").append(event.getExt().get("server_open_type"));
            }
            if (event.getExt().containsKey("online_count")) {
                detail.append("，onlineCount=").append(event.getExt().get("online_count"));
            }
            detail.append("，env=").append(report.get("env"))
                    .append("，total=").append(report.get("total"))
                    .append("，success=").append(report.get("success"))
                    .append("，failed=").append(report.get("failed"))
                    .append("，skipped=").append(report.get("skipped"));
            infoLogger.accept(detail.toString());
        } catch (Exception e) {
            recordEventFailure(event.getName(), e);
        }
    }

    private void recordUnconfiguredSkip() {
        long skipped = skippedUnconfigured.incrementAndGet();
        if (shouldLog(lastUnconfiguredWarnAt, UNCONFIGURED_WARN_INTERVAL_MS)) {
            warnLogger.accept("[sdk-event] 未配置中台SDK，已跳过事件上报，累计跳过=" + skipped);
        }
    }

    private void recordEventFailure(String eventName, Exception error) {
        long count = failed.incrementAndGet();
        if (!shouldLog(lastFailureWarnAt, WARN_INTERVAL_MS)) {
            return;
        }
        if (error instanceof SdkException) {
            warnLogger.accept("[sdk-event] " + eventName + "事件上报失败，"
                    + ((SdkException) error).toLogFields() + "，累计失败=" + count);
        } else {
            warnLogger.accept("[sdk-event] " + eventName + "事件上报异常："
                    + error.getClass().getSimpleName() + "，累计失败=" + count);
        }
    }

    private static boolean shouldLog(AtomicLong lastLoggedAt, long intervalMs) {
        long now = System.currentTimeMillis();
        long prev = lastLoggedAt.get();
        return now - prev >= intervalMs && lastLoggedAt.compareAndSet(prev, now);
    }

    long getFailedCount() {
        return failed.get();
    }

    long getDroppedCount() {
        return dropped.get();
    }

    long getSkippedUnconfiguredCount() {
        return skippedUnconfigured.get();
    }
}