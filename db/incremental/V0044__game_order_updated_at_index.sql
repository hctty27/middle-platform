-- V0044: 为运营分析增量同步订单新增 (updated_at, id) 索引。
-- 目标库：config_center。MySQL 8 支持在线无锁建索引。
ALTER TABLE game_order
    ADD KEY idx_updated_id (updated_at, id);
