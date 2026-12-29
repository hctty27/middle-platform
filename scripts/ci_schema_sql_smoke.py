#!/usr/bin/env python3
"""真实 MySQL 验证手动 SQL：新库初始化、已有库补表、数据保留和约束。"""

import os
import pathlib
import subprocess

MYSQL = ["mysql", "--protocol=tcp", "--host=127.0.0.1", "--user=root", "--batch", "--skip-column-names"]
ROOT = pathlib.Path(__file__).resolve().parents[1]


def mysql(statement="", database=None, script=None, ok=True):
    env = os.environ.copy()
    env["MYSQL_PWD"] = "integration-test"
    cmd = [*MYSQL]
    if database:
        cmd.append(database)
    result = subprocess.run(cmd, input=script if script is not None else statement,
                            text=True, capture_output=True, env=env)
    if (result.returncode == 0) != ok:
        raise AssertionError(f"MySQL 执行结果不符合预期，预期成功={ok}，退出码={result.returncode}: {result.stderr}")
    return result.stdout.strip()


def source(path):
    return (ROOT / path).read_text(encoding="utf-8")


def assert_sql(query, expected):
    actual = mysql(query)
    if actual != expected:
        raise AssertionError(f"{query}: {actual!r} != {expected!r}")


def verify_sql_layout():
    for name in ("config_center.sql", "config_access.sql", "ops_analytics.sql"):
        if not (ROOT / "db" / "full" / name).is_file():
            raise AssertionError(f"缺少全量 SQL: {name}")
    files = sorted((ROOT / "db" / "incremental").iterdir())
    if not files:
        raise AssertionError("增量 SQL 目录为空")
    for expected, path in enumerate(files, 1):
        if not path.is_file() or not path.name.startswith(f"V{expected:04d}__") or not path.name.endswith(".sql"):
            raise AssertionError(f"增量 SQL 编号不合法或不连续: {path.name}")


def main():
    verify_sql_layout()
    mysql("""CREATE DATABASE manual_fresh CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE DATABASE manual_existing CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE DATABASE manual_replica CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;""")
    mysql("""SET GLOBAL enforce_gtid_consistency=ON;
SET GLOBAL gtid_mode=OFF_PERMISSIVE;
SET GLOBAL gtid_mode=ON_PERMISSIVE;
SET GLOBAL gtid_mode=ON;""")
    assert_sql("SELECT @@GLOBAL.gtid_mode,@@GLOBAL.enforce_gtid_consistency", "ON\tON")

    init = source("db/full/config_center.sql")
    order = source("db/incremental/V0001__add_game_order.sql")
    replica = source("db/full/config_access.sql")

    mysql(database="manual_fresh", script=init)
    # V0035: backfill paid orders only; preserve unrelated channel configuration.
    mysql("CREATE DATABASE manual_payment_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_payment_upgrade", script=order)
    mysql(database="manual_payment_upgrade", script="""CREATE TABLE sdk_channel_app (id BIGINT PRIMARY KEY, config JSON NOT NULL, updated_at DATETIME NOT NULL);
      INSERT INTO sdk_channel_app VALUES (1, JSON_OBJECT('custom', 'keep'), UTC_TIMESTAMP()), (2, JSON_OBJECT(), UTC_TIMESTAMP());
      INSERT INTO game_order(appid,game_id,env,game_order_id,amount,attach,game_notify_url,payment_status) VALUES
        ('app',1,'test','paid',100,'','https://game.example/notify',1),
        ('app',1,'prod','unpaid',300,'','https://game.example/notify',0);""")
    mysql(database="manual_payment_upgrade", script=source("db/incremental/V0035__channel_amount_check.sql"))
    mysql(database="manual_payment_upgrade", script=source("db/incremental/V0036__manual_payment_fulfillment.sql"))
    mysql("UPDATE manual_payment_upgrade.game_order SET notify_status=3 WHERE payment_status=1")
    assert_sql("SELECT COUNT(*) FROM manual_payment_upgrade.game_order WHERE notify_status=3", "1")
    mysql("UPDATE manual_payment_upgrade.game_order SET notify_status=4 WHERE payment_status=1")
    assert_sql("SELECT COUNT(*) FROM manual_payment_upgrade.game_order WHERE notify_status=4", "1")
    mysql("UPDATE manual_payment_upgrade.game_order SET notify_status=5", ok=False)
    assert_sql("SELECT amount,paid_amount FROM manual_payment_upgrade.game_order ORDER BY id", "100\t100\n300\tNULL")
    assert_sql("SELECT JSON_TYPE(JSON_EXTRACT(config,'$.amountCheck')),JSON_UNQUOTE(JSON_EXTRACT(config,'$.amountCheck')) FROM manual_payment_upgrade.sdk_channel_app ORDER BY id", "BOOLEAN\ttrue\nBOOLEAN\ttrue")
    assert_sql("SELECT JSON_UNQUOTE(JSON_EXTRACT(config,'$.custom')) FROM manual_payment_upgrade.sdk_channel_app WHERE id=1", "keep")
    assert_sql("""SELECT COUNT(*) FROM information_schema.tables
WHERE table_schema='manual_fresh' AND table_name IN
('config_revision','config_node','config_node_change_log','config_subscriber',
'config_subscriber_delivery_state','sdk_channel_app','sdk_node_config','game_order')""", "8")
    assert_sql("""SELECT COUNT(*) FROM information_schema.tables
WHERE table_schema='manual_fresh' AND table_name='config_schema_migrations'""", "0")
    # 归档表随权威库初始化；存量升级幂等且保留历史记录。
    assert_sql("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema='manual_fresh' AND table_name='sdk_event_archive'", "1")
    mysql("CREATE DATABASE manual_archive_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    archive_migration = source("db/incremental/V0031__create_sdk_event_archive.sql")
    mysql(database="manual_archive_upgrade", script=archive_migration)
    mysql("INSERT INTO manual_archive_upgrade.sdk_event_archive (id,channel_app_id,event_type,env,data) VALUES ('0123456789abcdef0123456789abcdef',42,'role_login','prod',JSON_OBJECT('event','role_login'))")
    mysql(database="manual_archive_upgrade", script=archive_migration)
    assert_sql("SELECT COUNT(*) FROM manual_archive_upgrade.sdk_event_archive WHERE channel_app_id=42 AND env='prod'", "1")
    assert_sql("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='manual_archive_upgrade' AND table_name='sdk_event_archive'", "6")
    assert_sql("SELECT enabled FROM manual_fresh.sdk_service WHERE code='user_check'", "1")
    restore = source("db/incremental/V0015__restore_user_check_service.sql")
    # 已有自定义数据必须在重复执行恢复脚本时保留。
    mysql("""UPDATE manual_fresh.sdk_service SET enabled=0,description='自定义' WHERE code='user_check';
      INSERT INTO manual_fresh.sdk_service_channel (service_id,channel_app_id,env,enabled,config)
      SELECT id,900,'test',0,JSON_OBJECT('retained',true) FROM manual_fresh.sdk_service WHERE code='user_check';""")
    mysql(database="manual_fresh", script=restore)
    mysql(database="manual_fresh", script=restore)
    assert_sql("SELECT enabled,description FROM manual_fresh.sdk_service WHERE code='user_check'", "0\t自定义")
    assert_sql("""SELECT ch.enabled,JSON_UNQUOTE(JSON_EXTRACT(ch.config,'$.retained'))
      FROM manual_fresh.sdk_service_channel ch JOIN manual_fresh.sdk_service sv ON sv.id=ch.service_id
      WHERE sv.code='user_check' AND ch.channel_app_id=900""", "0\ttrue")
    # 历史 V0014 的破坏性操作仅在隔离场景演练，升级时绝不可重跑。
    mysql(database="manual_fresh", script=source("db/incremental/V0014__remove_user_check_service.sql"))
    assert_sql("SELECT COUNT(*) FROM manual_fresh.sdk_service WHERE code='user_check'", "0")
    assert_sql("SELECT COUNT(*) FROM manual_fresh.sdk_service_channel WHERE channel_app_id=900", "0")
    mysql(database="manual_fresh", script=restore)
    mysql(database="manual_fresh", script=restore)
    assert_sql("SELECT COUNT(*),MIN(enabled) FROM manual_fresh.sdk_service WHERE code='user_check'", "1\t1")
    assert_sql("SELECT COUNT(*) FROM manual_fresh.sdk_service WHERE code='role_query'", "1")
    # 人工重复执行完整初始化必须拒绝，不允许静默覆盖旧数据。
    mysql(database="manual_fresh", script=init, ok=False)

    # 演练现有节点 JSON 数据复制与渠道包保留，旧字段清理由管理员另行执行。
    mysql("""INSERT INTO manual_fresh.config_node
      (id,node_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES(801,'game','domestic','sdk_demo','SDK Demo',1,
      '{"gameSecret":"example-key","serviceAdapters":{"user_check":"standard"},"custom":"keep"}',
      UTC_TIMESTAMP(3),UTC_TIMESTAMP(3));""")
    mysql("RENAME TABLE manual_fresh.sdk_channel_app TO manual_fresh.config_channel_app")
    sdk_migration = source("db/incremental/V0009__migrate_sdk_node_config.sql")
    # 新库已有 sdk_node_config，只执行数据复制段和表重命名，完整 SQL 应在旧库执行。
    sdk_copy = sdk_migration[sdk_migration.index("INSERT INTO sdk_node_config("):]
    mysql(database="manual_fresh",script=sdk_copy)
    assert_sql("""SELECT JSON_UNQUOTE(JSON_EXTRACT(config,'$.gameSecret'))
      FROM manual_fresh.sdk_node_config WHERE node_id=801""", "example-key")
    assert_sql("""SELECT JSON_UNQUOTE(JSON_EXTRACT(config,'$.custom'))
      FROM manual_fresh.config_node WHERE id=801""", "keep")

    # 运营地区新字段采用手动 SQL 升级；验证旧游戏自动回填国内且重复执行被拒绝。
    mysql("CREATE DATABASE manual_market_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_market_upgrade", script=init)
    mysql("""ALTER TABLE manual_market_upgrade.config_node DROP CHECK chk_config_node_market_type;
ALTER TABLE manual_market_upgrade.config_node DROP COLUMN market_type;
INSERT INTO manual_market_upgrade.config_node
(id,node_type,code,name,status,config,created_at,updated_at)
VALUES(901,'game','legacy','Legacy',1,'{}',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3));""")
    market_migration = source("db/incremental/V0011__add_game_market_type.sql")
    mysql(database="manual_market_upgrade", script=market_migration)
    assert_sql("SELECT market_type FROM manual_market_upgrade.config_node WHERE id=901", "domestic")
    mysql(database="manual_market_upgrade", script=market_migration, ok=False)

    # 模拟历史订阅表升级：将原 Webhook 专用密钥列改为双向同步签名密钥列。
    mysql("CREATE DATABASE manual_subscriber_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_subscriber_upgrade", script="""CREATE TABLE config_subscriber (
      id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
      code VARCHAR(128) NOT NULL UNIQUE,
      callback_url VARCHAR(1024) NOT NULL,
      webhook_secret VARCHAR(255) NOT NULL,
      enabled TINYINT NOT NULL DEFAULT 1,
      created_at DATETIME(6) NOT NULL,
      updated_at DATETIME(6) NOT NULL
    );
    INSERT INTO config_subscriber
      (code,callback_url,webhook_secret,created_at,updated_at)
      VALUES ('access-a','https://access.example.com/callback',
              'subscriber-secret-0123456789abcdef',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));""")
    subscriber_migration = source("db/incremental/V0012__rename_webhook_secret_to_signing_secret.sql")
    mysql(database="manual_subscriber_upgrade", script=subscriber_migration)
    assert_sql("""SELECT signing_secret FROM manual_subscriber_upgrade.config_subscriber
      WHERE code='access-a'""", "subscriber-secret-0123456789abcdef")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_subscriber_upgrade' AND table_name='config_subscriber'
        AND column_name='webhook_secret'""", "0")
    assert_sql("""SELECT COUNT(*) FROM information_schema.statistics
      WHERE table_schema='manual_subscriber_upgrade' AND table_name='config_subscriber'
        AND index_name='uq_config_subscriber_signing_secret'
        AND column_name='signing_secret' AND non_unique=0""", "1")
    mysql(database="manual_subscriber_upgrade", script=subscriber_migration, ok=False)

    # 模拟从历史 V11 权威库升级：保留旧版本表与真实业务节点，手动添加订单表。
    mysql(database="manual_existing", script=init)
    mysql("""DROP TABLE manual_existing.game_order;
CREATE TABLE manual_existing.config_schema_migrations(
id TINYINT PRIMARY KEY,version INT NOT NULL,dirty BOOLEAN NOT NULL,updated_at DATETIME(6) NOT NULL);
INSERT INTO manual_existing.config_schema_migrations VALUES(1,11,0,UTC_TIMESTAMP(6));
INSERT INTO manual_existing.config_node
(id,node_type,market_type,code,name,status,config,created_at,updated_at)
VALUES(101,'game','domestic','demo','Demo',1,'{}',UTC_TIMESTAMP(3),UTC_TIMESTAMP(3));""")
    mysql(database="manual_existing", script=order)
    assert_sql("SELECT COUNT(*) FROM manual_existing.config_node WHERE id=101", "1")
    assert_sql("SELECT version,dirty FROM manual_existing.config_schema_migrations WHERE id=1", "11\t0")
    assert_sql("SELECT COUNT(*) FROM manual_existing.game_order", "0")
    mysql(database="manual_existing", script=order, ok=False)
    mysql("""INSERT INTO manual_existing.game_order
(appid,game_id,env,game_order_id,amount,attach,game_notify_url)
VALUES ('app1',101,'test','g1',600,'','https://game.example.com/notify');""")
    mysql("""INSERT INTO manual_existing.game_order
(appid,game_id,env,game_order_id,amount,attach,game_notify_url)
VALUES ('app1',101,'test','g1',600,'','https://game.example.com/notify');""", ok=False)

    # 从当前通用绑定表升级到渠道专用表，保留事件上报绑定。
    mysql("CREATE DATABASE manual_service_current CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_service_current", script="""CREATE TABLE sdk_service (
      id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
      code VARCHAR(64) COLLATE utf8mb4_bin NOT NULL,
      name VARCHAR(100) NOT NULL,
      scope_type VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
      description VARCHAR(500) NOT NULL DEFAULT '',
      enabled TINYINT NOT NULL DEFAULT 1,
      created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      UNIQUE KEY uk_sdk_service_code (code),
      CONSTRAINT chk_sdk_service_scope CHECK (scope_type IN ('channel_app','server_group'))
    );
    CREATE TABLE sdk_channel_app (id BIGINT PRIMARY KEY);
    INSERT INTO sdk_channel_app (id) VALUES (900);
    CREATE TABLE sdk_service_binding (
      id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
      service_id BIGINT NOT NULL,
      target_id BIGINT NOT NULL,
      env VARCHAR(16) COLLATE utf8mb4_bin NOT NULL,
      enabled TINYINT NOT NULL DEFAULT 0,
      config JSON NOT NULL,
      created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      UNIQUE KEY uk_sdk_service_binding (service_id,target_id,env),
      KEY idx_sdk_binding_target (target_id,env),
      CONSTRAINT fk_sdk_binding_service FOREIGN KEY (service_id)
        REFERENCES sdk_service(id) ON DELETE RESTRICT,
      CONSTRAINT chk_sdk_binding_env CHECK (env IN ('prod','test','review')),
      CONSTRAINT chk_sdk_binding_enabled CHECK (enabled IN (0,1)),
      CONSTRAINT chk_sdk_binding_config CHECK (JSON_TYPE(config)='OBJECT')
    );
    INSERT INTO sdk_service (id,code,name,scope_type,enabled)
      VALUES (11,'event_report','事件上报','channel_app',1),
             (12,'role_query','角色查询','channel_app',1);
    INSERT INTO sdk_service_binding (id,service_id,target_id,env,enabled,config)
      VALUES (77,11,900,'test',1,'{"retained":true}'),
             (78,12,900,'test',1,'{}');
    """)

    migration = source("db/incremental/V0003__migrate_sdk_service_channel.sql")
    mysql(database="manual_service_current", script=migration)
    assert_sql("""SELECT id,service_id,channel_app_id,env,enabled,
JSON_UNQUOTE(JSON_EXTRACT(config,'$.retained'))
FROM manual_service_current.sdk_service_channel""", "77\t11\t900\ttest\t1\ttrue")
    assert_sql("SELECT code FROM manual_service_current.sdk_service", "event_report")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
WHERE table_schema='manual_service_current' AND table_name='sdk_service'
  AND column_name='scope_type'""", "0")
    assert_sql("""SELECT COUNT(*) FROM information_schema.tables
WHERE table_schema='manual_service_current' AND table_name='sdk_service_binding'""", "0")
    assert_sql("""SELECT COUNT(*) FROM information_schema.table_constraints
WHERE constraint_schema='manual_service_current'
  AND table_name='sdk_service_channel'
  AND constraint_name IN
    ('fk_sdk_channel_service','chk_sdk_channel_env',
     'chk_sdk_channel_enabled','chk_sdk_channel_config')""", "4")
    # 重复迁移与重复渠道绑定均应被拒绝。
    mysql(database="manual_service_current", script=migration, ok=False)
    mysql("""INSERT INTO manual_service_current.sdk_service_channel
(service_id,channel_app_id,env,enabled,config)
VALUES (11,900,'test',0,'{}');""", ok=False)

    mysql(database="manual_replica", script=replica)
    assert_sql("SELECT epoch,revision FROM manual_replica.config_sync_state WHERE id=1", "NULL\t0")
    assert_sql("""SELECT COUNT(*) FROM information_schema.table_constraints
      WHERE constraint_schema='manual_replica' AND table_name='config_node'
        AND constraint_name='chk_replica_node_market_type'""", "1")
    mysql("""INSERT INTO manual_replica.config_node
      (id,node_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES (1,'game','overseas','g','Game',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));
      INSERT INTO manual_replica.config_node
      (id,game_id,node_type,env_type,code,name,status,config,created_at,updated_at)
      VALUES (2,1,'region','prod','r','Region',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));""")
    assert_sql("SELECT market_type FROM manual_replica.config_node WHERE id=1", "overseas")
    assert_sql("SELECT market_type FROM manual_replica.config_node WHERE id=2", "NULL")
    mysql("""INSERT INTO manual_replica.config_node
      (id,node_type,code,name,status,config,created_at,updated_at)
      VALUES (3,'game','bad','Bad',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));""", ok=False)
    mysql("""INSERT INTO manual_replica.config_node
      (id,game_id,node_type,env_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES (4,1,'region','test','domestic','r2','Region',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));""", ok=False)
    mysql(database="manual_replica", script=replica, ok=False)

    # 已有接入副本补上游戏运营地区：旧游戏回填国内，非游戏保持为空，重复执行被拒绝。
    mysql("CREATE DATABASE manual_replica_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_replica_upgrade", script=replica)
    mysql("""ALTER TABLE manual_replica_upgrade.config_node DROP CHECK chk_replica_node_market_type;
      ALTER TABLE manual_replica_upgrade.config_node DROP COLUMN market_type;
      INSERT INTO manual_replica_upgrade.config_node
      (id,node_type,code,name,status,config,created_at,updated_at)
      VALUES (11,'game','legacy','Legacy',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));
      INSERT INTO manual_replica_upgrade.config_node
      (id,game_id,node_type,env_type,code,name,status,config,created_at,updated_at)
      VALUES (12,11,'region','test','r','Region',1,'{}',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6));""")
    access_market = source("db/incremental/V0018__add_config_access_game_market_type.sql")
    mysql(database="manual_replica_upgrade", script=access_market)
    assert_sql("SELECT market_type FROM manual_replica_upgrade.config_node WHERE id=11", "domestic")
    assert_sql("SELECT market_type FROM manual_replica_upgrade.config_node WHERE id=12", "NULL")
    mysql(database="manual_replica_upgrade", script=access_market, ok=False)
    # 秒级时间迁移：模拟 V0016/V0017 后的 DATETIME(3) 结构，验证历史小数秒截断而非四舍五入。
    mysql("""CREATE DATABASE manual_seconds_center CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE DATABASE manual_seconds_access CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;""")
    mysql(database="manual_seconds_center", script=init)
    mysql(database="manual_seconds_access", script=replica)
    mysql(database="manual_seconds_center", script="""ALTER TABLE config_node
      MODIFY created_at DATETIME(3) NOT NULL, MODIFY updated_at DATETIME(3) NOT NULL;
    ALTER TABLE sdk_node_config
      MODIFY created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      MODIFY updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3);
    ALTER TABLE config_node_change_log MODIFY created_at DATETIME(3) NOT NULL;
    ALTER TABLE config_subscriber
      MODIFY created_at DATETIME(3) NOT NULL, MODIFY updated_at DATETIME(3) NOT NULL;
    ALTER TABLE config_subscriber_delivery_state
      MODIFY lease_until DATETIME(3) NULL,
      MODIFY next_attempt_at DATETIME(3) NOT NULL, MODIFY updated_at DATETIME(3) NOT NULL;
    ALTER TABLE sdk_channel_app
      MODIFY created_at DATETIME(3) NOT NULL, MODIFY updated_at DATETIME(3) NOT NULL;
    ALTER TABLE game_order
      MODIFY paid_at DATETIME(3) DEFAULT NULL,
      MODIFY last_notify_at DATETIME(3) DEFAULT NULL,
      MODIFY notify_success_at DATETIME(3) DEFAULT NULL,
      MODIFY next_notify_at DATETIME(3) DEFAULT NULL,
      MODIFY created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      MODIFY updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3);
    ALTER TABLE sdk_service
      MODIFY created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      MODIFY updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3);
    ALTER TABLE sdk_service_channel
      MODIFY created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
      MODIFY updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3);
    INSERT INTO config_node
      (id,node_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES (1001,'game','domestic','seconds-check','Seconds',1,'{}',
              '2026-11-16 04:05:06.600','2026-11-16 04:05:06.900');
    INSERT INTO game_order
      (appid,game_id,env,game_order_id,amount,attach,game_notify_url,
       paid_at,last_notify_at,notify_success_at,next_notify_at,created_at,updated_at)
      VALUES ('seconds-app',1001,'test','seconds-order',100,'','https://game.example.com/notify',
              '2026-11-16 04:05:06.900','2026-11-16 04:05:07.600',
              '2026-11-16 04:05:08.700','2026-11-16 04:05:09.800',
              '2026-11-16 04:05:10.900','2026-11-16 04:05:11.900');""")
    mysql(database="manual_seconds_access", script="""ALTER TABLE config_node
      MODIFY created_at DATETIME(3) NOT NULL, MODIFY updated_at DATETIME(3) NOT NULL;
    ALTER TABLE config_sync_state MODIFY updated_at DATETIME(3) NOT NULL;
    INSERT INTO config_node
      (id,node_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES (1001,'game','domestic','seconds-check','Seconds',1,'{}',
              '2026-11-16 04:05:06.600','2026-11-16 04:05:06.900');
    UPDATE config_sync_state SET updated_at='2026-11-16 04:05:07.900' WHERE id=1;""")
    mysql(database="manual_seconds_center", script=source("db/incremental/V0019__config_center_second_timestamps.sql"))
    mysql(database="manual_seconds_access", script=source("db/incremental/V0020__config_access_second_timestamps.sql"))
    assert_sql("""SELECT DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s.%f')
      FROM manual_seconds_center.config_node WHERE id=1001""", "2026-11-16 04:05:06.000000")
    assert_sql("""SELECT DATE_FORMAT(paid_at,'%Y-%m-%d %H:%i:%s.%f'),
      DATE_FORMAT(created_at,'%Y-%m-%d %H:%i:%s.%f')
      FROM manual_seconds_center.game_order WHERE game_order_id='seconds-order'""",
      "2026-11-16 04:05:06.000000\t2026-11-16 04:05:10.000000")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_seconds_center' AND data_type='datetime'
        AND table_name IN ('config_node','sdk_node_config','config_node_change_log',
          'config_subscriber','config_subscriber_delivery_state','sdk_channel_app',
          'game_order','sdk_service','sdk_service_channel')
        AND datetime_precision=0""", "22")
    assert_sql("""SELECT DATE_FORMAT(updated_at,'%Y-%m-%d %H:%i:%s.%f')
      FROM manual_seconds_access.config_sync_state WHERE id=1""", "2026-11-16 04:05:07.000000")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_seconds_access' AND data_type='datetime'
        AND datetime_precision=0""", "3")
    # 秒级迁移允许安全重跑，已截断的数据不会再次改变。
    mysql(database="manual_seconds_center", script=source("db/incremental/V0019__config_center_second_timestamps.sql"))
    mysql(database="manual_seconds_access", script=source("db/incremental/V0020__config_access_second_timestamps.sql"))

    # 从上一版真实约束形态重建旧库，验证冲突拦截、数据保留与副本全量刷新。
    mysql("CREATE DATABASE manual_review CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_review", script=init)
    mysql(database="manual_review", script=source("db/incremental/V0022__config_center_test_review_region_type.sql"))
    mysql(database="manual_review", script="""ALTER TABLE sdk_channel_app
      ADD COLUMN review_server_group_id BIGINT NULL,
      ADD CONSTRAINT fk_app_review_group FOREIGN KEY(review_server_group_id) REFERENCES config_node(id) ON DELETE RESTRICT;
    ALTER TABLE sdk_service_channel DROP CHECK chk_sdk_channel_env,
      ADD CONSTRAINT chk_sdk_channel_env CHECK(env IN ('prod','test','review'));
    INSERT INTO config_node(id,game_id,region_id,node_type,env_type,market_type,code,name,status,config,created_at,updated_at) VALUES
      (1,NULL,NULL,'game',NULL,'domestic','g','Game',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (2,1,NULL,'region','test',NULL,'t','Test',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (3,1,NULL,'region','review',NULL,'r','Review',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (4,1,NULL,'region','test_review',NULL,'s','Shared',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (5,1,NULL,'region','prod',NULL,'p','Prod',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (10,1,2,'server_group',NULL,NULL,'tg','Test group',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (11,1,3,'server_group',NULL,NULL,'rg','Review group',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (12,1,4,'server_group',NULL,NULL,'sg','Shared group',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP()),
      (13,1,5,'server_group',NULL,NULL,'pg','Prod group',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP());
    INSERT INTO sdk_channel_app(id,game_id,code,name,status,config,created_at,updated_at,prod_server_group_id,test_server_group_id,review_server_group_id) VALUES
      (101,1,'review-only','Review only',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP(),13,NULL,11),
      (102,1,'same','Same',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP(),13,12,12),
      (103,1,'conflict','Conflict',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP(),NULL,10,11);
    INSERT INTO sdk_service_channel(service_id,channel_app_id,env,enabled,config)
      SELECT id,101,'review',1,JSON_OBJECT('keep',true) FROM sdk_service WHERE code='user_check';
    INSERT INTO sdk_service_channel(service_id,channel_app_id,env,enabled,config)
      SELECT id,102,'review',1,JSON_OBJECT() FROM sdk_service WHERE code='user_check';
    INSERT INTO sdk_service_channel(service_id,channel_app_id,env,enabled,config)
      SELECT id,102,'test',0,JSON_OBJECT() FROM sdk_service WHERE code='user_check';
    INSERT INTO game_order(appid,game_id,env,game_order_id,amount,attach,game_notify_url)
      VALUES('review-only',1,'review','historic-order',100,'','https://game.example.com/pay');""")
    migration = source("db/incremental/V0026__config_center_test_prod.sql")
    old_epoch = mysql("SELECT epoch FROM manual_review.config_revision WHERE id=1")
    mysql(database="manual_review", script=migration, ok=False)
    assert_sql("SELECT test_server_group_id,review_server_group_id FROM manual_review.sdk_channel_app WHERE id=103", "10\t11")
    assert_sql("SELECT env_type FROM manual_review.config_node WHERE id=3", "review")
    mysql("UPDATE manual_review.sdk_channel_app SET review_server_group_id=NULL WHERE id=103")
    mysql(database="manual_review", script=migration, ok=False)
    assert_sql("SELECT COUNT(*) FROM manual_review.sdk_service_channel WHERE env='review'", "2")
    mysql("UPDATE manual_review.sdk_service_channel SET enabled=1 WHERE channel_app_id=102 AND env='test'")
    mysql(database="manual_review", script=migration)
    assert_sql("SELECT test_server_group_id,prod_server_group_id FROM manual_review.sdk_channel_app WHERE id=101", "11\t13")
    assert_sql("SELECT COUNT(*) FROM manual_review.config_node WHERE env_type IN ('review','test_review')", "0")
    assert_sql("SELECT COUNT(*) FROM manual_review.sdk_service_channel WHERE env='review'", "0")
    assert_sql("SELECT enabled,JSON_UNQUOTE(JSON_EXTRACT(config,'$.keep')) FROM manual_review.sdk_service_channel WHERE channel_app_id=101 AND env='test'", "1\ttrue")
    assert_sql("SELECT COUNT(*) FROM manual_review.sdk_service_channel WHERE channel_app_id=102", "1")
    assert_sql("SELECT env,game_notify_url FROM manual_review.game_order WHERE game_order_id='historic-order'", "review\thttps://game.example.com/pay")
    assert_sql("SELECT revision FROM manual_review.config_revision WHERE id=1", "2")
    assert_sql("SELECT COUNT(*) FROM manual_review.config_node_change_log WHERE operation='UPSERT'", "2")
    if mysql("SELECT epoch FROM manual_review.config_revision WHERE id=1") == old_epoch:
        raise AssertionError("迁移未切换同步世代")
    assert_sql("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='manual_review' AND table_name='sdk_channel_app' AND column_name='review_server_group_id'", "0")
    mysql("UPDATE manual_review.config_node SET env_type='review' WHERE id=3", ok=False)
    mysql("UPDATE manual_review.sdk_service_channel SET env='review' WHERE channel_app_id=101", ok=False)

    mysql("CREATE DATABASE manual_review_access CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_review_access", script=replica)
    mysql(database="manual_review_access", script=source("db/incremental/V0023__config_access_test_review_region_type.sql"))
    mysql(database="manual_review_access", script="""INSERT INTO config_node
      (id,game_id,region_id,node_type,env_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES(3,1,NULL,'region','review',NULL,'r','Review',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP());
      UPDATE config_sync_state SET epoch=UUID(),revision=5 WHERE id=1;""")
    mysql(database="manual_review_access", script=source("db/incremental/V0027__config_access_test_prod.sql"))
    assert_sql("SELECT env_type FROM manual_review_access.config_node WHERE id=3", "test")
    assert_sql("SELECT epoch,revision FROM manual_review_access.config_sync_state WHERE id=1", "NULL\t0")
    mysql("UPDATE manual_review_access.config_node SET env_type='test_review' WHERE id=3", ok=False)

    # V0028：独立旧库升级，验证新旧库的种子一致性、已有数据与约束。
    event_migration = source("db/incremental/V0028__event_mapping_engine.sql")
    mysql("CREATE DATABASE manual_event_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_event_upgrade", script=init)
    # 还原 V0028 之前的业务库：按依赖顺序移除新增表，保留所有旧表。
    mysql(database="manual_event_upgrade", script="""DROP TABLE sdk_platform_event_mapping;
      DROP TABLE sdk_event_definition;
      DROP TABLE sdk_event_platform;
      INSERT INTO config_node(id,node_type,market_type,code,name,status,config,created_at,updated_at)
      VALUES (601,'game','domestic','event-legacy','Legacy',1,'{}',UTC_TIMESTAMP(),UTC_TIMESTAMP());
      INSERT INTO sdk_channel_app(id,game_id,code,name,status,config,created_at,updated_at)
      VALUES (602,601,'event-app','Event app',1,JSON_OBJECT('eventReportChannel','fangzhou'),UTC_TIMESTAMP(),UTC_TIMESTAMP());
      INSERT INTO sdk_service_channel(service_id,channel_app_id,env,enabled,config)
      SELECT id,602,'test',1,JSON_OBJECT('keep',true) FROM sdk_service WHERE code='event_report';""")
    mysql(database="manual_event_upgrade", script=event_migration)
    standard_migration = source("db/incremental/V0030__standard_event_schema.sql")
    # Customized mappings must not be silently overwritten by V0030.
    mysql(database="manual_event_upgrade", script="""UPDATE sdk_platform_event_mapping SET mapping_config=JSON_ARRAY(JSON_OBJECT('from','/ext/test','to','/ext/test')) WHERE id=1;""")
    mysql(database="manual_event_upgrade", script=standard_migration, ok=False)
    assert_sql("SELECT COUNT(*) FROM manual_event_upgrade.sdk_event_definition WHERE validation_mode='schema'", "0")
    # Restore the original seed for the actual migration test.
    mysql(database="manual_event_upgrade", script="DROP TABLE sdk_platform_event_mapping; DROP TABLE sdk_event_definition; DROP TABLE sdk_event_platform;")
    mysql(database="manual_event_upgrade", script=event_migration)
    mysql(database="manual_event_upgrade", script=standard_migration)
    mysql(database="manual_event_upgrade", script=standard_migration)
    mysql(database="manual_event_upgrade", script=source("db/incremental/V0032__event_default_archive.sql"))
    online_migration = source("db/incremental/V0034__server_online_event.sql")
    mysql(database="manual_event_upgrade", script=online_migration)
    mysql(database="manual_event_upgrade", script=online_migration)
    level_up_migration = source("db/incremental/V0040__role_level_up_event.sql")
    mysql(database="manual_event_upgrade", script=level_up_migration)
    mysql(database="manual_event_upgrade", script=level_up_migration)
    stage_pass_migration = source("db/incremental/V0042__role_stage_pass_event.sql")
    mysql(database="manual_event_upgrade", script=stage_pass_migration)
    mysql(database="manual_event_upgrade", script=stage_pass_migration)
    # V0034–V0042 依赖旧字段，只在历史库上重放。全量库已是 V0047 之后的结构。
    assert_sql("""SELECT COUNT(*) FROM manual_event_upgrade.sdk_event_definition
      WHERE (event_code='server_online' AND default_archive=0)
         OR (event_code IN ('role_level_up','role_stage_pass') AND default_archive=1)""", "3")
    cleanup_archive = source("db/incremental/V0047__drop_default_archive.sql")
    mysql(database="manual_event_upgrade", script=cleanup_archive)
    mysql(database="manual_event_upgrade", script=cleanup_archive)
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema IN ('manual_fresh','manual_event_upgrade')
        AND table_name='sdk_event_definition' AND column_name='default_archive'""", "0")
    for database in ("manual_fresh", "manual_event_upgrade"):
        assert_sql(f"""SELECT COUNT(*) FROM {database}.sdk_event_definition
          WHERE event_scope='server' AND event_code='server_online'
          AND JSON_LENGTH(ext_schema,'$.required')=3
          AND JSON_CONTAINS(JSON_EXTRACT(ext_schema,'$.required'),JSON_QUOTE('online_count'))=1
          AND JSON_CONTAINS_PATH(ext_schema,'one','$.properties.profession_id','$.properties.profession_name')=0""", "1")
        assert_sql(f"""SELECT COUNT(*) FROM {database}.sdk_event_definition
          WHERE event_scope='game' AND event_code='role_level_up'
          AND JSON_LENGTH(ext_schema,'$.required')=1
          AND JSON_CONTAINS(JSON_EXTRACT(ext_schema,'$.required'),JSON_QUOTE('role'))=1
          AND JSON_CONTAINS(JSON_EXTRACT(ext_schema,'$.properties.role.required'),JSON_QUOTE('role_level'))=1
          AND JSON_CONTAINS_PATH(ext_schema,'one','$.properties.previous_level')=1
          AND JSON_CONTAINS_PATH(ext_schema,'one','$.properties.family','$.properties.combat_power')=0""", "1")
        assert_sql(f"""SELECT COUNT(*) FROM {database}.sdk_event_definition
          WHERE event_scope='game' AND event_code='role_stage_pass'
          AND JSON_LENGTH(ext_schema,'$.required')=2
          AND JSON_CONTAINS(JSON_EXTRACT(ext_schema,'$.required'),JSON_QUOTE('role'))=1
          AND JSON_CONTAINS(JSON_EXTRACT(ext_schema,'$.required'),JSON_QUOTE('stage_id'))=1
          AND JSON_CONTAINS_PATH(ext_schema,'all','$.properties.stage_name','$.properties.previous_stage_id')=1""", "1")
        assert_sql(f"""SELECT COUNT(*) FROM information_schema.columns
          WHERE table_schema='{database}' AND table_name IN
          ('sdk_event_definition','sdk_event_platform','sdk_platform_event_mapping')
          AND column_name IN ('created_at','updated_at') AND data_type='datetime'
          AND datetime_precision=0""", "6")
        assert_sql(f"SELECT COUNT(*) FROM {database}.sdk_event_definition WHERE enabled=1 AND validation_mode='schema'", "10")
        assert_sql(f"SELECT COUNT(*) FROM {database}.sdk_event_platform WHERE enabled=1 AND protocol_code='legacy_openapi_v1'", "2")
        assert_sql(f"SELECT COUNT(*) FROM {database}.sdk_platform_event_mapping WHERE enabled=1 AND version=2", "8")
        assert_sql(f"""SELECT CONCAT(p.code,':',d.event_scope,':',d.event_code,':',m.platform_event)
          FROM {database}.sdk_platform_event_mapping m
          JOIN {database}.sdk_event_definition d ON d.id=m.definition_id
          JOIN {database}.sdk_event_platform p ON p.id=m.platform_id
          ORDER BY p.code,d.event_code""",
          "fangzhou:game:role_active:role_login\nfangzhou:game:role_chat:chat\nfangzhou:game:role_create:role_create\n"
          "fangzhou:game:role_create_effective:role_create_effective\nfangzhou:game:role_login:login\n"
          "fangzhou:game:role_offline:offline\nfangzhou:server:server_online:online\nwanxin:game:role_chat:chat\nwanxin:server:server_open:open_server_notice")
    # 比较全量和增量的实际映射数据，而非只验证表存在。
    def catalog_rows(database):
        return mysql(f"""SELECT p.code,d.event_scope,d.event_code,d.aliases,d.validation_mode,
          d.ext_schema,m.platform_event,m.mapping_config
          FROM {database}.sdk_platform_event_mapping m
          JOIN {database}.sdk_event_definition d ON d.id=m.definition_id
          JOIN {database}.sdk_event_platform p ON p.id=m.platform_id
          ORDER BY p.code,d.event_code""")
    if catalog_rows("manual_fresh") != catalog_rows("manual_event_upgrade"):
        raise AssertionError("V0028 全量与增量事件配置不一致")
    assert_sql("""SELECT JSON_UNQUOTE(JSON_EXTRACT(a.config,'$.eventReportChannel')),
      JSON_UNQUOTE(JSON_EXTRACT(a.config,'$.eventArchive.enabled')),
      JSON_CONTAINS(JSON_EXTRACT(a.config,'$.eventArchive.eventTypes'),JSON_QUOTE('role_level_up')),
      JSON_CONTAINS(JSON_EXTRACT(a.config,'$.eventArchive.eventTypes'),JSON_QUOTE('role_stage_pass')),
      ch.enabled,JSON_UNQUOTE(JSON_EXTRACT(ch.config,'$.keep'))
      FROM manual_event_upgrade.sdk_channel_app a
      JOIN manual_event_upgrade.sdk_service_channel ch ON ch.channel_app_id=a.id
      WHERE a.id=602""", "fangzhou\ttrue\t1\t1\t1\ttrue")
    mysql(database="manual_event_upgrade", script="""INSERT INTO sdk_platform_event_mapping
      (platform_id,definition_id,platform_event,mapping_config)
      SELECT platform_id,definition_id,'duplicate',JSON_ARRAY() FROM sdk_platform_event_mapping LIMIT 1;""", ok=False)
    mysql(database="manual_event_upgrade", script="""INSERT INTO sdk_platform_event_mapping
      (platform_id,definition_id,platform_event,mapping_config)
      VALUES(999999,999999,'invalid',JSON_ARRAY());""", ok=False)
    mysql(database="manual_event_upgrade", script=event_migration, ok=False)
    assert_sql("SELECT COUNT(*) FROM manual_event_upgrade.sdk_platform_event_mapping", "9")

    # V0041 / V0043: 订单身份字段规范化（方式 B 两步零中断迁移）与新库列断言。
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_fresh' AND table_name='game_order'
        AND column_name IN ('role_id','original_server_id','current_server_id','open_id')""", "4")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_fresh' AND table_name='game_order'
        AND column_name IN ('user_id','area_id')""", "0")
    mysql("CREATE DATABASE manual_order_identity_upgrade CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;")
    mysql(database="manual_order_identity_upgrade", script=order)
    mysql(database="manual_order_identity_upgrade", script=source("db/incremental/V0025__config_center_order_identity.sql"))
    mysql(database="manual_order_identity_upgrade", script="""INSERT INTO game_order
      (appid,game_id,env,game_order_id,amount,attach,user_id,area_id,open_id,game_notify_url)
      VALUES ('app',1,'prod','ord_with_id',100,'',12345,7,'open-1','https://game.example/notify'),
             ('app',1,'prod','ord_empty',200,'',NULL,NULL,NULL,'https://game.example/notify');""")
    mysql(database="manual_order_identity_upgrade", script=source("db/incremental/V0041__game_order_identity_expand.sql"))
    assert_sql("""SELECT game_order_id,role_id,original_server_id,current_server_id,open_id,user_id,area_id
      FROM manual_order_identity_upgrade.game_order ORDER BY game_order_id""",
      "ord_empty\tNULL\tNULL\tNULL\tNULL\tNULL\tNULL\nord_with_id\t12345\tNULL\t7\topen-1\t12345\t7")
    # 模拟滚动发布窗口内旧版 sdk-core 写入的订单，执行 V0043 前会兜底回填再删旧列。
    mysql(database="manual_order_identity_upgrade", script="""INSERT INTO game_order
      (appid,game_id,env,game_order_id,amount,attach,user_id,area_id,open_id,game_notify_url)
      VALUES ('app',1,'prod','ord_during_rollout',300,'',67890,9,'open-2','https://game.example/notify');""")
    mysql(database="manual_order_identity_upgrade", script=source("db/incremental/V0043__game_order_identity_drop_legacy.sql"))
    assert_sql("""SELECT game_order_id,role_id,original_server_id,current_server_id,open_id
      FROM manual_order_identity_upgrade.game_order ORDER BY game_order_id""",
      "ord_during_rollout\t67890\tNULL\t9\topen-2\nord_empty\tNULL\tNULL\tNULL\tNULL\nord_with_id\t12345\tNULL\t7\topen-1")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns
      WHERE table_schema='manual_order_identity_upgrade' AND table_name='game_order'
        AND column_name IN ('user_id','area_id')""", "0")

    # 独立运营分析 MySQL 库：与 config_center 彻底解耦，幂等初始化业务及认证表。
    assert_sql("""SELECT COUNT(*) FROM information_schema.tables
      WHERE table_schema='manual_fresh' AND table_name LIKE 'analytics_%'""", "0")
    mysql("CREATE DATABASE manual_ops_analytics CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;")
    ops_analytics_sql = source("db/full/ops_analytics.sql")
    mysql(database="manual_ops_analytics", script=ops_analytics_sql)
    mysql(database="manual_ops_analytics", script=ops_analytics_sql)
    assert_sql("""SELECT COUNT(*) FROM information_schema.tables
      WHERE table_schema='manual_ops_analytics' AND table_name IN (
        'analytics_mcp_key','analytics_mcp_audit_log','analytics_notify_channel',
        'analytics_monitor_rule','analytics_monitor_event',
        'analytics_pinned_card','analytics_ai_session','analytics_user','analytics_user_game',
        'analytics_auth_session','analytics_sso_event','analytics_auth_audit'
      )""", "12")

    migration = source("db/ops_analytics/migrations/V0001__personal_mcp.sql")
    mysql(database="manual_ops_analytics", script="""
      ALTER TABLE analytics_user DROP COLUMN data_scopes_json;
      ALTER TABLE analytics_monitor_rule DROP INDEX idx_game_scope, DROP COLUMN region_id, DROP COLUMN server_group_id;
      ALTER TABLE analytics_monitor_event DROP INDEX idx_game_scope, DROP COLUMN region_id, DROP COLUMN server_group_id, DROP COLUMN env;
      INSERT INTO analytics_user (sso_user_id,role,status) VALUES (17,'viewer','active');
      INSERT INTO analytics_user_game (user_id,game_id,created_by) SELECT id,7,'admin' FROM analytics_user WHERE sso_user_id=17;
      ALTER TABLE analytics_mcp_key DROP INDEX uk_mcp_owner, DROP COLUMN owner_user_id;
      ALTER TABLE analytics_mcp_audit_log DROP COLUMN sso_user_id;
      INSERT INTO analytics_mcp_key(name,key_prefix,key_hash,allowed_game_ids_json) VALUES
        ('legacy1','one',REPEAT('a',64),'[]'),('legacy2','two',REPEAT('b',64),'[5]');""")
    for _ in range(2):
        mysql(database="manual_ops_analytics", script=migration)
        mysql(database="manual_ops_analytics", script=source("db/ops_analytics/migrations/V0002__data_scope.sql"))
        mysql(database="manual_ops_analytics", script=source("db/ops_analytics/migrations/V0003__monitor_scope.sql"))
        mysql(database="manual_ops_analytics", script=source("db/ops_analytics/migrations/V0004__query_window.sql"))
    assert_sql("""SELECT COUNT(*) FROM manual_ops_analytics.analytics_user u
      JOIN manual_ops_analytics.analytics_user_game g ON u.id=g.user_id
      WHERE u.sso_user_id=17 AND u.data_scopes_json IS NULL AND g.game_id=7""", "1")
    assert_sql("""SELECT COUNT(*) FROM information_schema.columns WHERE table_schema='manual_ops_analytics'
      AND table_name IN ('analytics_monitor_rule','analytics_monitor_event')
      AND column_name IN ('region_id','server_group_id','env')""", "6")
    assert_sql("SELECT COUNT(*) FROM manual_ops_analytics.analytics_mcp_key WHERE owner_user_id IS NULL", "2")
    mysql("UPDATE manual_ops_analytics.analytics_mcp_key SET owner_user_id=42", ok=False)
    assert_sql("SELECT COUNT(sso_user_id) FROM manual_ops_analytics.analytics_mcp_audit_log", "0")

    print("通过：手动 SQL 初始化、升级、现有事件绑定保留、GTID 与数据库约束", flush=True)


if __name__ == "__main__":
    main()
