-- 目标库：config_center。升级 sdk-service 前手工执行；不覆盖已有开关，不补开存量渠道。
INSERT INTO sdk_service (code,name,description,enabled)
SELECT 'ad_reward','激励视频发放奖励','平台确认激励视频观看后同步通知游戏服发放奖励',0
WHERE NOT EXISTS (SELECT 1 FROM sdk_service WHERE code='ad_reward');
