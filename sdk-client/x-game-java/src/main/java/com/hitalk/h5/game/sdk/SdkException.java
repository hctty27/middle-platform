package com.hitalk.h5.game.sdk;

import java.io.IOException;

/** SDK 请求失败；异常摘要不包含请求或服务端非预期原始内容。 */
public final class SdkException extends IOException {
    public enum Category {
        NETWORK("网络异常"),
        TIMEOUT("请求超时"),
        HTTP("HTTP状态异常"),
        BUSINESS("业务返回失败"),
        INVALID_RESPONSE("响应格式异常"),
        ORDER_NOT_CONFIRMED("订单登记未确认");

        private final String label;

        Category(String label) {
            this.label = label;
        }

        /** 供日志展示的中文名称；枚举常量本身保持英文以兼容现有引用。 */
        public String getLabel() {
            return label;
        }
    }

    public enum OrderConfirmationReason {
        INVALID_DATA,
        ORDER_ID_MISMATCH,
        STATUS_NOT_REGISTERED
    }

    private final Category category;
    private final Integer httpStatus;
    private final Long businessCode;
    private final OrderConfirmationReason orderConfirmationReason;
    private final String requestId;
    private final String serverMessage;
    private final String causeType;

    SdkException(Category category, Integer httpStatus, Long businessCode,
                 String requestId, String serverMessage, String causeType) {
        this(category, httpStatus, businessCode, null, requestId, serverMessage, causeType);
    }

    SdkException(OrderConfirmationReason reason, String requestId) {
        this(Category.ORDER_NOT_CONFIRMED, 200, 0L, reason, requestId, null, null);
    }

    private SdkException(Category category, Integer httpStatus, Long businessCode,
                         OrderConfirmationReason orderConfirmationReason,
                         String requestId, String serverMessage, String causeType) {
        super(formatMessage(category, httpStatus, businessCode, orderConfirmationReason,
                requestId, serverMessage, causeType));
        this.category = category;
        this.httpStatus = httpStatus;
        this.businessCode = businessCode;
        this.orderConfirmationReason = orderConfirmationReason;
        this.requestId = requestId;
        this.serverMessage = serverMessage;
        this.causeType = causeType;
    }

    private static String formatMessage(Category category, Integer httpStatus, Long businessCode,
                                        OrderConfirmationReason orderConfirmationReason,
                                        String requestId, String serverMessage, String causeType) {
        StringBuilder message = new StringBuilder("SDK请求失败：").append(category.getLabel());
        appendIfPresent(message, "，HTTP ", httpStatus);
        appendIfPresent(message, "，业务码 ", businessCode);
        appendIfPresent(message, "，服务端提示：", serverMessage);
        appendIfPresent(message, "，原因：", causeType);
        appendIfPresent(message, "，确认原因：", orderConfirmationReason);
        appendIfPresent(message, "，requestId=", requestId);
        return message.toString();
    }

    /** 返回供结构化日志拼接的安全诊断字段。 */
    public String toLogFields() {
        StringBuilder details = new StringBuilder("category=").append(category);
        appendIfPresent(details, " httpStatus=", httpStatus);
        appendIfPresent(details, " businessCode=", businessCode);
        appendIfPresent(details, " reason=", orderConfirmationReason);
        appendIfPresent(details, " requestId=", requestId);
        appendIfPresent(details, " cause=", causeType);
        appendIfPresent(details, " msg=", serverMessage);
        return details.toString();
    }

    private static void appendIfPresent(StringBuilder sb, String prefix, Object value) {
        if (value != null) {
            sb.append(prefix).append(value);
        }
    }

    public Category getCategory() {
        return category;
    }

    public Integer getHttpStatus() {
        return httpStatus;
    }

    public Long getBusinessCode() {
        return businessCode;
    }

    public OrderConfirmationReason getOrderConfirmationReason() {
        return orderConfirmationReason;
    }

    public String getRequestId() {
        return requestId;
    }

    public String getServerMessage() {
        return serverMessage;
    }

    public String getCauseType() {
        return causeType;
    }
}