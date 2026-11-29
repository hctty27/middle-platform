-- Read-only preflight for collapsing review into test. Run on config_center.
-- Any differing non-null groups or differing effective service settings require an explicit decision.
SELECT id, game_id, code, test_server_group_id, review_server_group_id
FROM sdk_channel_app
WHERE review_server_group_id IS NOT NULL
ORDER BY game_id, id;

-- Conflicting bindings: do not pick one silently.
SELECT id, game_id, code, test_server_group_id, review_server_group_id
FROM sdk_channel_app
WHERE test_server_group_id IS NOT NULL
  AND review_server_group_id IS NOT NULL
  AND test_server_group_id <> review_server_group_id;

-- Review service bindings and test counterparts, including missing counterparts.
SELECT r.channel_app_id, r.service_id, t.id AS test_binding_id,
       t.enabled AS test_enabled, r.enabled AS review_enabled,
       t.config AS test_config, r.config AS review_config
FROM sdk_service_channel r
LEFT JOIN sdk_service_channel t
  ON t.channel_app_id = r.channel_app_id AND t.service_id = r.service_id AND t.env = 'test'
WHERE r.env = 'review'
  AND (t.id IS NULL OR t.enabled <> r.enabled OR NOT (t.config <=> r.config));

-- Test-only bindings are also behavior changes for former review callers.
SELECT t.channel_app_id, t.service_id, t.enabled, t.config
FROM sdk_service_channel t
LEFT JOIN sdk_service_channel r
  ON r.channel_app_id = t.channel_app_id AND r.service_id = t.service_id AND r.env = 'review'
WHERE t.env = 'test' AND r.id IS NULL;

SELECT id, game_id, env_type FROM config_node
WHERE node_type = 'region' AND env_type IN ('review', 'test_review');

-- Preserve historical order values and callback URLs; count outstanding work.
SELECT env, payment_status, notify_status, COUNT(*) AS order_count
FROM game_order WHERE env = 'review'
GROUP BY env, payment_status, notify_status;
