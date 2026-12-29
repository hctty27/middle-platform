"""Offline DDL checks. --docker also exercises fresh install and upgrade in disposable containers."""
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]


def sql(name):
    return (ROOT / name).read_text(encoding='utf-8')


standalone = sql('schema_standalone.sql')
replicated = sql('schema_replicated.sql')
migration = sql('migrations/20261229_server_key_standalone.sql')
legacy = standalone
assert 'dwd_server_' not in sql('migrations/20261225_replay_safe_view.sql')
assert 'ops_analytics.schema_migrations' in standalone
assert 'ops_analytics.schema_migrations' in replicated
assert 'ReplicatedReplacingMergeTree' in replicated.split('ops_analytics.schema_migrations')[1]
assert 'ops_analytics.schema_migrations' in sql('migrations/20261229_schema_migrations_standalone.sql')
assert 'ReplicatedReplacingMergeTree' in sql('migrations/20261229_schema_migrations_replicated.sql')
assert not re.search(r'\b(DROP|TRUNCATE)\b|dwd_server_(open|online)\s+FINAL', migration, re.I)
assert migration.index('SET final = 0;') < migration.index('INSERT INTO')
assert migration.index('SET optimize_on_insert = 0;') < migration.index('INSERT INTO')
for kind, suffix, view_file in [
    ('open', '', '20261222_product_and_views.sql'),
    ('online', ', stat_time_5m', '20261223_server_online_view.sql'),
]:
    table = f'ops_analytics.dwd_server_{kind}'
    key = 'game_id, env, region_id, server_group_id, server_id' + suffix
    order = f'ORDER BY ({key});'
    legacy = legacy.replace(order, f'ORDER BY (game_id, env, server_id{suffix});')
    view = f'CREATE OR REPLACE VIEW ops_analytics.v_server_{kind}'
    expected = sql('migrations/' + view_file).split(view)[1].split(';')[0]
    assert 'region_id,' in expected and 'server_group_id,' in expected and f'FROM {table} FINAL' in expected
    for ddl in (standalone, replicated, migration):
        stmt = next(s for s in ddl.split(';') if 'CREATE TABLE' in s and table in s)
        assert stmt.endswith(order[:-1]) and 'ReplacingMergeTree(' in stmt and 'ingested_at)' in stmt
        if suffix:
            assert 'PARTITION BY toYYYYMM(stat_time_5m)' in stmt
        if ddl != migration:
            assert ddl.split(view)[1].split(';')[0] == expected
    assert f'SELECT * FROM {table};' in migration
    assert f'uniqExact(tuple({key}))' in migration
    assert migration.index(f'{kind} count mismatch') < migration.index('EXCHANGE TABLES')
    assert f'EXCHANGE TABLES {table} AND {table}__server_key_swap;' in migration
print('Server DDL, views and migration checks passed')

seed = """
SYSTEM STOP MERGES ops_analytics.dwd_server_open;
SYSTEM STOP MERGES ops_analytics.dwd_server_online;
SET optimize_on_insert = 0;
INSERT INTO ops_analytics.dwd_server_open
(game_id, env, region_id, server_group_id, server_id, server_name, open_time, ingested_at)
VALUES (1,'test',1,1,'7','old',100,100), (1,'test',1,1,'7','new',100,200),
       (1,'test',2,1,'7','region',100,300), (1,'test',1,2,'7','group',100,400);
INSERT INTO ops_analytics.dwd_server_online
(game_id, env, region_id, server_group_id, server_id, stat_time_5m, event_time, online_count, ingested_at)
VALUES (1,'test',1,1,'7',300,300,99,301), (1,'test',1,1,'7',300,300,1,302),
       (1,'test',2,1,'7',300,300,2,303), (1,'test',1,2,'7',300,300,3,304),
       (1,'test',1,1,'7',600,600,4,601);
"""
checks = """
SELECT throwIf(count() != 3 OR countIf(server_name = 'new') != 1, 'open isolation failed')
FROM ops_analytics.v_server_open;
SELECT throwIf(count() != 4 OR sum(online_count) != 10, 'online isolation failed')
FROM ops_analytics.v_server_online;
"""
backup = """
SELECT throwIf(count() != 4, 'old open rows missing') FROM ops_analytics.dwd_server_open__server_key_swap;
SELECT throwIf(count() != 5, 'old online rows missing') FROM ops_analytics.dwd_server_online__server_key_swap;
"""
if sys.argv[1:] == ['--docker']:
    for batch in (standalone + seed + checks, legacy + seed + 'SET final = 1;\n' + migration + checks + backup):
        subprocess.run(['docker', 'run', '--rm', '-i', '--network=none', '--pull=never', '--entrypoint',
                        'clickhouse', 'clickhouse/clickhouse-server:26.8', 'local', '--multiquery'],
                       input=batch.encode(), check=True)
    print('Fresh install and migration passed')
