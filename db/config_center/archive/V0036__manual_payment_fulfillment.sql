-- 目标数据库：config_center。先备份并执行 V0035，再执行本迁移。
ALTER TABLE game_order
    DROP CHECK chk_order_notify,
    MODIFY COLUMN notify_status TINYINT UNSIGNED NOT NULL DEFAULT 0 COMMENT '0待通知 1成功 2失败 3待人工发货 4禁止发货',
    ADD CONSTRAINT chk_order_notify CHECK (notify_status IN (0,1,2,3,4));
