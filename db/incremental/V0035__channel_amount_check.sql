-- 渠道包全局金额校验与实际支付金额；先备份 config_center 再执行。
ALTER TABLE game_order
    MODIFY COLUMN amount BIGINT UNSIGNED NOT NULL COMMENT '下单金额，人民币分',
    ADD COLUMN paid_amount BIGINT UNSIGNED DEFAULT NULL COMMENT '实际支付金额，人民币分' AFTER amount;

UPDATE game_order
SET paid_amount = amount
WHERE payment_status = 1 AND paid_amount IS NULL;

UPDATE sdk_channel_app
SET config = JSON_SET(config, '$.amountCheck', CAST('true' AS JSON)),
    updated_at = UTC_TIMESTAMP()
WHERE JSON_CONTAINS_PATH(config, 'one', '$.amountCheck') = 0
   OR JSON_TYPE(JSON_EXTRACT(config, '$.amountCheck')) <> 'BOOLEAN';
