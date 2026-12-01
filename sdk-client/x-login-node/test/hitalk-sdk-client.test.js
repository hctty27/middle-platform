'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('http');
const https = require('https');
const {EventEmitter} = require('events');
const fs = require('fs');
const path = require('path');
const sdk = require('../src/hitalk-sdk-client');
const pkg = require('../package.json');

test('VERSION 与 package.json 及文件头注释保持一致', () => {
    assert.equal(sdk.VERSION, pkg.version);
    const firstLine = fs.readFileSync(path.join(__dirname, '../src/hitalk-sdk-client.js'), 'utf8').split(/\r?\n/)[0];
    assert.ok(firstLine.includes('v' + sdk.VERSION));
});

const config = {sdk_url: 'https://middle.example/prefix/', sdk_secret: 'test-only-secret'};
const vectorBody = Buffer.from('{"open_id":"u1"}');
const vectorSig = '0ca1a59483b60e1dfa889a2a6c2b82976c3c7a7278fc930a0e5f8d82622130f6';

test('isValidAppId 与 Java/Go 保持同一约束', () => {
    for (const valid of ['a', '110006', 'app_1-2', 'app.1:2', 'A'.repeat(128)]) {
        assert.equal(sdk.isValidAppId(valid), true, valid);
    }
    for (const invalid of ['', null, undefined, 123, '_app', '-app', '.app', ':app', 'bad/app', 'a'.repeat(129)]) {
        assert.equal(sdk.isValidAppId(invalid), false, String(invalid));
    }
});

test('sign 与 verify：标准向量、错误密钥、空白密钥、超时、查询串、非法头和超大包校验', () => {
    assert.equal(sdk.sign('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorBody), vectorSig);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).ok, true);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app.1:2', '1700000000', '0123456789abcdef',
        sdk.sign('game-secret', 'POST', '/api/sdk/role/query', 'app.1:2', '1700000000', '0123456789abcdef', vectorBody),
        vectorBody, 1700000000).ok, true);
    assert.equal(sdk.verify('', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 401);
    assert.equal(sdk.verify('   ', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 401);
    assert.equal(sdk.verify('other', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 401);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000 + 301).status, 401);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query?q=1', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 400);
    assert.equal(sdk.verify('game-secret', 'GET', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 400);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'bad/app', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 400);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', '_app', '1700000000', '0123456789abcdef', vectorSig, vectorBody, 1700000000).status, 400);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', 'bad-nonce', vectorSig, vectorBody, 1700000000).status, 401);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', '0'.repeat(64), vectorBody, 1700000000).status, 401);
    assert.equal(sdk.verify('game-secret', 'POST', '/api/sdk/role/query', 'app1', '1700000000', '0123456789abcdef', vectorSig, Buffer.alloc(sdk.MAX_BODY + 1), 1700000000).status, 400);
});

test('parseRoleQuery / parseServerQuery / parseRoleControl / page 参数与边界校验', () => {
    assert.deepEqual(sdk.parseRoleQuery(Buffer.from('{"open_id":"u1","extension":"ext"}')), {
        ok: true,
        value: {open_id: 'u1', extension: 'ext'}
    });
    assert.equal(sdk.parseRoleQuery(Buffer.from('{}')).status, 400);
    assert.equal(sdk.parseRoleQuery(Buffer.from('{"open_id":"u1","extra":"1"}')).status, 400);
    assert.equal(sdk.parseRoleQuery(Buffer.from('{"open_id":123}')).status, 400);
    assert.equal(sdk.parseRoleQuery(Buffer.from('[]')).status, 400);

    assert.deepEqual(sdk.parseServerQuery(Buffer.from('{"page":2,"zonekey":"fz"}')), {
        ok: true,
        value: {page: 2, page_size: 1000, zonekey: 'fz'}
    });
    assert.equal(sdk.parseServerQuery(Buffer.from('{"zonekey":"fz"}')).status, 400);
    assert.equal(sdk.parseServerQuery(Buffer.from('{"page":0}')).status, 400);
    assert.equal(sdk.parseServerQuery(Buffer.from('{"page":1,"page_size":1001}')).status, 400);

    assert.deepEqual(sdk.parseRoleControl(Buffer.from('{"type":"close","open_id":"u1","duration":60}')), {
        ok: true,
        value: {type: 'close', open_id: 'u1', duration: 60}
    });
    assert.equal(sdk.parseRoleControl(Buffer.from('{"type":"close","ip":"127.0.0.1","duration":0}')).ok, true);
    assert.equal(sdk.parseRoleControl(Buffer.from('{"type":"close","ip":"not-an-ip","duration":0}')).status, 400);
    assert.equal(sdk.parseRoleControl(Buffer.from('{"type":"close","open_id":"u1"}')).status, 400);
    assert.equal(sdk.parseRoleControl(Buffer.from('{"type":"invalid","open_id":"u1"}')).status, 400);
    assert.equal(sdk.parseRoleControl(Buffer.from('{"type":"close","duration":60}')).status, 400);

    assert.deepEqual(sdk.page([1, 2, 3, 4, 5], 2, 2), {total: 5, list: [3, 4]});
});

test('resolveRuntime 沿用生产标志、保留前缀与原始 secret，并拒绝非法或缺失配置', () => {
    const prod = sdk.resolveRuntime(config, true, '/api/service/user/check');
    assert.equal(prod.env, 'prod');
    assert.equal(prod.prefix, '/prefix');
    assert.equal(prod.path, '/prefix/api/service/user/check/prod');
    assert.equal(prod.secret, config.sdk_secret);

    assert.equal(sdk.resolveRuntime({...config, sdk_env: 'review'}, true, '/api/service/user/check').env, 'prod');
    assert.equal(sdk.resolveRuntime({...config, sdk_env: 'prod'}, false, '/api/service/user/check').env, 'test');
    assert.equal(sdk.resolveRuntime({...config, sdk_url: 'http://localhost:8080/'}, false).port, '8080');
    assert.equal(sdk.resolveRuntime({...config, sdk_url: 'https://[::1]:8443/prefix'}, true).hostname, '::1');
    assert.equal(sdk.resolveRuntime({...config, sdk_secret: ' raw-secret '}, true).secret, ' raw-secret ');

    for (const sdk_url of ['', 'ftp://host', 'https://u:p@host', 'https://host/?x=1', 'https://host/#x',
        'https://host/a/../b', 'https://host/a/./b', 'https://host/.', 'https://host/%2e%2e',
        'https://host/a%2fb', 'https://host/a%5cb', 'https://host/a\\b', 'https://host/a b']) {
        assert.throws(() => sdk.resolveRuntime({...config, sdk_url}, true));
    }
    assert.throws(() => sdk.resolveRuntime({}, true));
    assert.throws(() => sdk.resolveRuntime({...config, sdk_secret: ''}, true));
    assert.throws(() => sdk.resolveRuntime({...config, sdk_secret: '   '}, true));
});

test('confirmed 仅接受明确业务确认 {code: 0, data: true}', () => {
    assert.equal(sdk.confirmed({code: 0, data: true}), true);
    for (const result of [null, true, [], 'ok', {code: '0', data: true}, {code: 0, data: 1},
        {code: 1, data: true}, {code: 0, data: false}]) {
        assert.equal(sdk.confirmed(result), false);
    }
});

test('checkUser 按 UTF-8 字节与前缀签名，通过 onError 输出安全诊断且异常 fail closed', async () => {
    for (const [isProduct, env] of [[true, 'prod'], [false, 'test']]) {
        let calls = 0;
        assert.equal(await sdk.checkUser({appId: 'app.1:2', openId: '用户', config, isProduct}, {
            postJson: async (options, raw) => {
                calls++;
                assert.equal(raw.toString(), '{"open_id":"用户"}');
                assert.equal(options.path, '/prefix/api/service/user/check/' + env);
                assert.equal(options.timeout, 6000);
                assert.equal(options.headers['x-signature'], sdk.sign(config.sdk_secret, 'POST', options.path,
                    'app.1:2', options.headers['x-timestamp'], options.headers['x-nonce'], raw));
                assert.match(options.headers['x-nonce'], /^[a-f0-9]{16}$/);
                return {code: 0, data: true};
            }
        }), true);
        assert.equal(calls, 1);
    }

    let calls = 0;
    const dependencies = {postJson: async () => { calls++; return {code: 0, data: true}; }};
    const paramErrors = [];
    for (const input of [{appId: 'bad/id'}, {appId: '_app'}, {openId: ''}, {openId: 'x'.repeat(257)}]) {
        assert.equal(await sdk.checkUser({
            appId: 'app', openId: 'u', config, ...input,
            onError: detail => paramErrors.push(detail)
        }, dependencies), false);
    }
    assert.equal(paramErrors.length, 4);
    assert.ok(paramErrors.every(d => d.category === 'INVALID_INPUT' && d.summary.includes('category=INVALID_INPUT')));

    const configErrors = [];
    for (const cfg of [{...config, sdk_secret: ''}, null]) {
        assert.equal(await sdk.checkUser({
            appId: 'app', openId: 'u', config: cfg,
            onError: detail => configErrors.push(detail)
        }, dependencies), false);
    }
    assert.equal(configErrors.length, 2);
    assert.ok(configErrors.every(d => d.category === 'UNCONFIGURED'));
    assert.equal(calls, 0);

    const bizErrors = [];
    assert.equal(await sdk.checkUser({
        appId: 'app', openId: 'u', config,
        onError: detail => bizErrors.push(detail)
    }, {
        postJsonDetailed: async () => ({
            ok: true, status: 200, requestId: 'req-user-1',
            value: {code: 1, message: '用户信息不存在'}
        })
    }), false);
    assert.equal(bizErrors[0].category, 'BUSINESS');
    assert.equal(bizErrors[0].businessCode, 1);
    assert.equal(bizErrors[0].requestId, 'req-user-1');
    assert.equal(bizErrors[0].summary, 'category=BUSINESS httpStatus=200 businessCode=1 requestId=req-user-1 msg=用户信息不存在');

    const invalidRespErrors = [];
    assert.equal(await sdk.checkUser({
        appId: 'app', openId: 'u', config,
        onError: detail => invalidRespErrors.push(detail)
    }, {
        postJsonDetailed: async () => ({ok: true, status: 200, requestId: 'req-user-2', value: {code: 0, data: false}})
    }), false);
    assert.equal(invalidRespErrors[0].category, 'INVALID_RESPONSE');

    assert.equal(await sdk.checkUser({
        appId: 'app', openId: 'u', config,
        onError: detail => {
            assert.equal(detail.category, 'NETWORK');
            assert.equal(detail.cause, 'ECONNRESET');
            assert.ok(!detail.summary.includes('secret must not be logged'));
            throw new Error('onError error must not escape');
        }
    }, {
        postJson: async () => {
            const err = new Error('secret must not be logged');
            err.code = 'ECONNRESET';
            throw err;
        }
    }), false);
});

async function withServer(handler, run) {
    const server = http.createServer(handler);
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    try {
        return await run({
            protocol: 'http:',
            hostname: '127.0.0.1',
            port: server.address().port,
            path: '/check',
            timeout: 1000,
            headers: {}
        }, server);
    } finally {
        server.closeAllConnections();
        await new Promise(resolve => server.close(resolve));
    }
}

const raw = Buffer.from('{"open_id":"u"}');

test('postJson 与 postJsonDetailed：严格要求 HTTP 200、解析安全错误字段且不泄露非 JSON 原文', async () => {
    for (const status of [200, 201, 302, 401, 500]) {
        await withServer((req, res) => { res.writeHead(status); res.end('{"code":0,"data":true}'); }, async options => {
            assert.equal(sdk.confirmed(await sdk.postJson(options, raw)), status === 200);
        });
    }

    await withServer((req, res) => {
        res.writeHead(401, {'Content-Type': 'application/json', 'X-Request-ID': 'req-401'});
        res.end(JSON.stringify({code: 401, message: '请求签名\n不匹配\t请检查'}));
    }, async options => {
        const res = await sdk.postJsonDetailed(options, raw);
        assert.equal(res.ok, false);
        assert.equal(res.category, 'HTTP');
        assert.equal(res.httpStatus, 401);
        assert.equal(res.businessCode, 401);
        assert.equal(res.requestId, 'req-401');
        assert.equal(res.serverMessage, '请求签名 不匹配 请检查');
        assert.equal(res.summary, 'category=HTTP httpStatus=401 businessCode=401 requestId=req-401 msg=请求签名 不匹配 请检查');
    });

    await withServer((req, res) => {
        res.writeHead(400, {'X-Request-ID': 'bad req/id'});
        res.end(JSON.stringify({code: 400, message: 'a'.repeat(200)}));
    }, async options => {
        const res = await sdk.postJsonDetailed(options, raw);
        assert.equal(res.ok, false);
        assert.equal(res.category, 'HTTP');
        assert.equal(res.httpStatus, 400);
        assert.equal(res.businessCode, 400);
        assert.equal(res.requestId, null);
        assert.equal(res.serverMessage.length, 163);
        assert.ok(res.serverMessage.endsWith('...'));
    });

    await withServer((req, res) => {
        res.writeHead(500);
        res.end('secret raw error body must never leak');
    }, async options => {
        const res = await sdk.postJsonDetailed(options, raw);
        assert.equal(res.category, 'HTTP');
        assert.equal(res.httpStatus, 500);
        assert.equal(res.businessCode, null);
        assert.equal(res.serverMessage, null);
        assert.ok(!res.summary.includes('secret'));
    });

    for (const body of ['not-json', 'x'.repeat(sdk.MAX_RESPONSE_BYTES + 1)]) {
        await withServer((req, res) => res.end(body), async options => {
            const res = await sdk.postJsonDetailed(options, raw);
            assert.equal(res.ok, false);
            assert.equal(res.category, 'INVALID_RESPONSE');
            assert.equal(await sdk.postJson(options, raw), null);
        });
    }

    await withServer((req, res) => {
        res.writeHead(500);
        res.end('x'.repeat(sdk.MAX_RESPONSE_BYTES + 1));
    }, async options => {
        const res = await sdk.postJsonDetailed(options, raw);
        assert.equal(res.category, 'HTTP');
        assert.equal(res.httpStatus, 500);
        assert.equal(res.serverMessage, null);
    });

    await withServer((req, res) => {
        res.writeHead(200, {'Content-Length': '1000'});
        res.write('{"code":0,"data":true}');
        res.socket.end();
    }, async options => {
        const res = await sdk.postJsonDetailed(options, raw);
        assert.equal(res.category, 'NETWORK');
        assert.equal(res.cause, 'CONNECTION_CLOSED');
        assert.equal(await sdk.postJson(options, raw), null);
    });
});

test('postJson / postJsonDetailed 硬超时与 AbortController 取消', async () => {
    await withServer(() => {}, async options => {
        const start = Date.now();
        const timeoutRes = await sdk.postJsonDetailed({...options, timeout: 30}, raw);
        assert.equal(timeoutRes.category, 'TIMEOUT');
        assert.ok(Date.now() - start < 800);

        const controller = new AbortController();
        const pending = sdk.postJsonDetailed({...options, signal: controller.signal}, raw);
        controller.abort();
        assert.equal((await pending).category, 'ABORTED');
        assert.equal((await sdk.postJsonDetailed({...options, signal: controller.signal}, raw)).category, 'ABORTED');
    });
});

test('postJson HTTPS 校验证书并处理异常且不泄露请求头或 Error.message', async t => {
    const seen = [];
    t.mock.method(https, 'request', (options, callback) => {
        seen.push(options);
        const request = new EventEmitter();
        request.destroy = () => { request.destroyed = true; };
        request.end = body => {
            assert.equal(options.headers['Content-Length'], body.length);
            process.nextTick(() => {
                const response = new EventEmitter();
                response.statusCode = 500;
                response.complete = true;
                response.destroy = () => {};
                callback(response);
                response.emit('data', Buffer.from('{"code":0,"data":true}'));
                response.emit('end');
                request.emit('error', new Error('late error'));
                response.emit('error', new Error('late response error'));
                response.emit('end');
            });
        };
        return request;
    });
    assert.equal(await sdk.postJson({protocol: 'https:', hostname: 'example.test', path: '/', timeout: 100}, raw), null);
    assert.equal(seen[0].rejectUnauthorized, true);

    const requests = [];
    t.mock.method(https, 'request', () => {
        const request = new EventEmitter();
        request.end = () => {};
        request.destroy = () => {
            request.destroyed = true;
            process.nextTick(() => request.emit('error', new Error('late secret transport error')));
        };
        requests.push(request);
        return request;
    });
    const options = {protocol: 'https:', hostname: 'example.test', path: '/', timeout: 20, headers: {'x-signature': 'must-not-be-logged'}};
    const logs = [];
    t.mock.method(console, 'log', (...args) => logs.push(args));
    t.mock.method(console, 'error', (...args) => logs.push(args));
    assert.equal(await sdk.postJson(options, raw), null);
    assert.equal(requests[0].destroyed, true);
    const controller = new AbortController();
    const pending = sdk.postJson({...options, signal: controller.signal}, raw);
    controller.abort();
    assert.equal(await pending, null);
    assert.equal(requests[1].destroyed, true);
    t.mock.method(https, 'request', () => {
        const err = new Error('secret thrown error');
        err.code = 'ECONNREFUSED';
        throw err;
    });
    const thrownRes = await sdk.postJsonDetailed(options, raw);
    assert.equal(thrownRes.category, 'NETWORK');
    assert.equal(thrownRes.cause, 'ECONNREFUSED');
    assert.ok(!thrownRes.summary.includes('secret'));
    assert.deepEqual(logs, []);
});

test('postEventDetailed 与 createEventReporter：签名路径、64 KiB 限制、诊断告警与并发上限', async () => {
    const requests = [];
    let replyMode = 'ok';
    await withServer((req, res) => {
        const chunks = [];
        req.on('data', chunk => chunks.push(chunk));
        req.on('end', () => {
            requests.push({method: req.method, url: req.url, headers: req.headers, body: Buffer.concat(chunks)});
            if (replyMode === 'http401') {
                res.writeHead(401, {'Content-Type': 'application/json', 'X-Request-ID': 'evt-req-401'});
                res.end(JSON.stringify({code: 401, message: '签名不合法'}));
                return;
            }
            if (replyMode === 'bizFail') {
                res.writeHead(200, {'Content-Type': 'application/json', 'X-Request-ID': 'evt-req-biz'});
                res.end(JSON.stringify({code: 400, message: '渠道未启用'}));
                return;
            }
            res.end(JSON.stringify({code: 0, data: true}));
        });
    }, async (options) => {
        const localConfig = {sdk_url: 'http://127.0.0.1:' + options.port + '/sdk/', sdk_secret: config.sdk_secret};
        const payload = {event: 'chat', ext: {chat_type: 'cross_server', content: 'hi'}};
        for (const isProduct of [true, false]) {
            const report = sdk.createEventReporter(localConfig, isProduct);
            assert.equal(report.configured, true);
            assert.equal(await report('app.1:2', payload), true);
        }
        assert.deepEqual(requests.map(r => r.url), ['/sdk/api/service/events/prod', '/sdk/api/service/events/test']);
        for (const r of requests) {
            assert.equal(r.method, 'POST');
            assert.equal(r.headers['x-app-id'], 'app.1:2');
            assert.match(r.headers['x-nonce'], /^[0-9a-f]{16}$/);
            assert.equal(r.headers['x-signature'], sdk.sign(config.sdk_secret, r.method, r.url, 'app.1:2', r.headers['x-timestamp'], r.headers['x-nonce'], r.body));
            assert.deepEqual(JSON.parse(r.body), payload);
        }

        const tooLarge = await sdk.postEventDetailed(
            sdk.resolveRuntime(localConfig, false),
            'app_1',
            {event: 'chat', ext: {content: 'x'.repeat(sdk.MAX_EVENT_BODY_BYTES)}},
            {postJsonDetailed: () => { throw new Error('must not send oversized event'); }}
        );
        assert.equal(tooLarge.ok, false);
        assert.equal(tooLarge.category, 'INVALID_INPUT');
        assert.equal(tooLarge.cause, 'BODY_TOO_LARGE');

        const diagWarnings = [];
        const diagReporter = sdk.createEventReporter(localConfig, false, {
            warn: msg => diagWarnings.push(msg),
            warnIntervalMs: 0,
            label: '[sdk-event] 跨服聊天上报'
        });
        replyMode = 'http401';
        assert.equal(await diagReporter('app_1', {event: 'chat', ext: {content: 'secret-chat'}}), false);
        replyMode = 'bizFail';
        assert.equal(await diagReporter('app_1', {event: 'chat', ext: {content: 'secret-chat'}}), false);
        assert.equal(diagWarnings.length, 2);
        assert.equal(diagWarnings[0], '[sdk-event] 跨服聊天上报失败 category=HTTP httpStatus=401 businessCode=401 requestId=evt-req-401 msg=签名不合法');
        assert.equal(diagWarnings[1], '[sdk-event] 跨服聊天上报失败 category=BUSINESS httpStatus=200 businessCode=400 requestId=evt-req-biz msg=渠道未启用');
        for (const msg of diagWarnings) {
            assert.ok(!msg.includes(config.sdk_secret));
            assert.ok(!msg.includes('secret-chat'));
        }
    });

    let sendCalls = 0;
    const unconfiguredWarnings = [];
    const badReporter = sdk.createEventReporter({}, false, {
        warn: msg => unconfiguredWarnings.push(msg),
        label: '[test-event]',
        send: () => { ++sendCalls; return true; }
    });
    assert.equal(badReporter.configured, false);
    assert.equal(await badReporter('app_1', {event: 'chat'}), false);
    assert.equal(await badReporter('app_1', {event: 'chat'}), false);
    assert.equal(unconfiguredWarnings.length, 1);
    assert.equal(unconfiguredWarnings[0], '[test-event]缺少有效配置，已跳过');

    const okReporter = sdk.createEventReporter(config, false, {send: () => { ++sendCalls; return true; }});
    assert.equal(await okReporter('bad/id', {event: 'chat'}), false);
    assert.equal(await okReporter('_app', {event: 'chat'}), false);
    assert.equal(await okReporter('app_1', null), false);
    assert.equal(await okReporter('app_1', []), false);
    assert.equal(sendCalls, 0);

    const pending = [];
    const warnings = [];
    const report = sdk.createEventReporter(config, false, {
        warn: msg => warnings.push(msg),
        label: '[sdk-event] 跨服聊天上报',
        send: () => new Promise((resolve, reject) => pending.push({resolve, reject}))
    });
    const firstBatch = Array.from({length: 32}, () => report('app_1', {event: 'chat'}));
    assert.equal(await report('app_1', {event: 'chat'}), false);
    assert.equal(pending.length, 32);
    pending[0].reject(new Error('do not log'));
    assert.equal(await firstBatch[0], false);
    const next = report('app_1', {event: 'chat'});
    assert.equal(pending.length, 33);
    pending.slice(1).forEach(item => item.resolve(true));
    const results = await Promise.all([...firstBatch.slice(1), next]);
    assert.ok(results.every(Boolean));
    assert.equal(warnings.length, 1);
    assert.match(warnings[0], /并发已满/);
});
