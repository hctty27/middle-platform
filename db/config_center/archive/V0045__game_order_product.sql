-- V0045: game_order 增加可选商品/礼包字段（product_id / product_name），用于 SKU 维度营收分析。
-- 仅在 open_id 后追加可空列，不影响现有查询与历史数据；无需新增索引。
ALTER TABLE game_order
  ADD COLUMN product_id VARCHAR(128) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '商品/礼包 ID（可选）' AFTER open_id,
  ADD COLUMN product_name VARCHAR(256) COLLATE utf8mb4_bin DEFAULT NULL COMMENT '商品/礼包名称（可选）' AFTER product_id;
