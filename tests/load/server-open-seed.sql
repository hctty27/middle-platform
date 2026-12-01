-- Dedicated fixtures only for full API coverage and endpoint-qps preflight.
-- Keep existing single-package login/traffic fixtures unchanged.
INSERT INTO config_node
(id,game_id,region_id,node_type,env_type,market_type,code,name,status,config,created_at,updated_at)
VALUES
(4,NULL,NULL,'game',NULL,'domestic','load-open-game','Open Game',1,JSON_OBJECT(),UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(5,4,NULL,'region','test',NULL,'load-open-test','Open Test',1,JSON_OBJECT(),UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(6,4,5,'server_group',NULL,NULL,'load-open-group','Open Test Group',1,JSON_OBJECT(),UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(7,4,NULL,'region','prod',NULL,'load-open-prod','Open Prod',1,JSON_OBJECT(),UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(8,4,7,'server_group',NULL,NULL,'load-open-group','Open Prod Group',1,JSON_OBJECT(),UTC_TIMESTAMP(),UTC_TIMESTAMP());

INSERT INTO sdk_node_config(node_id,config) VALUES
(4,JSON_OBJECT('gameSecret','runner-load-game-only'));

INSERT INTO sdk_channel_app
(id,game_id,code,name,status,config,test_server_group_id,prod_server_group_id,created_at,updated_at)
VALUES
(2,4,'load-open-a','Open A',1,JSON_OBJECT('appSecret','runner-open-secret-a','eventReportChannel','wanxin','wanxinAppKey','key-a'),6,NULL,UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(3,4,'load-open-b','Open B',1,JSON_OBJECT('appSecret','runner-open-secret-b','eventReportChannel','wanxin','wanxinAppKey','key-b'),6,NULL,UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(4,4,'load-open-skip','Open Skip',1,JSON_OBJECT('appSecret','runner-open-secret-skip','eventReportChannel','fangzhou'),6,NULL,UTC_TIMESTAMP(),UTC_TIMESTAMP()),
(5,4,'load-open-prod','Open Prod',1,JSON_OBJECT('appSecret','runner-open-secret-prod','eventReportChannel','wanxin','wanxinAppKey','key-prod'),NULL,8,UTC_TIMESTAMP(),UTC_TIMESTAMP());

INSERT INTO sdk_service_channel(service_id,channel_app_id,env,enabled,config)
SELECT s.id,a.id,IF(a.code='load-open-prod','prod','test'),1,JSON_OBJECT()
FROM sdk_service s CROSS JOIN sdk_channel_app a
WHERE s.code='event_report' AND s.enabled=1 AND a.game_id=4;
