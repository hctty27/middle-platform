// hitalk-sdk-client v1.0.0 (source: middle-platform/sdk-client/x-login-node)
'use strict';

const VERSION = '1.0.0';
const crypto = require('crypto');
const http = require('http');
const https = require('https');
const net = require('net');
const {URL} = require('url');

const WINDOW_SECONDS = 5 * 60;
const MAX_BODY = 8 * 1024;
const MAX_RESPONSE_BYTES = 64 * 1024;
const MAX_EVENT_BODY_BYTES = 64 * 1024;
const DEFAULT_TIMEOUT_MS = 6000;
const DEFAULT_MAX_IN_FLIGHT = 32;
const DEFAULT_WARN_INTERVAL_MS = 10000;
const MAX_SERVER_MESSAGE_CHARS = 160;
const APP_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$/;
const REQUEST_ID_RE = /^[A-Za-z0-9._-]{1,64}$/;
const ERROR_CODE_RE = /^[A-Z0-9_.-]{1,64}$/i;

function isValidAppId(appId) {
    return typeof appId === 'string' && APP_ID_RE.test(appId);
}

function sanitizeRequestId(raw) {
    const value = Array.isArray(raw) ? raw[0] : raw;
    if (typeof value !== 'string') return null;
    const trimmed = value.trim();
    return REQUEST_ID_RE.test(trimmed) ? trimmed : null;
}

function sanitizeServerMessage(input) {
    if (typeof input !== 'string') return null;
    let cleaned = '';
    let pendingSpace = false;
    let truncated = false;
    for (let i = 0; i < input.length; i++) {
        const code = input.charCodeAt(i);
        const ch = input.charAt(i);
        const isControlOrSpace = code <= 0x1f || (code >= 0x7f && code <= 0x9f) || /\s/.test(ch);
        if (isControlOrSpace) {
            if (cleaned.length > 0) pendingSpace = true;
        } else {
            if (pendingSpace) {
                if (cleaned.length >= MAX_SERVER_MESSAGE_CHARS) {
                    truncated = true;
                    break;
                }
                cleaned += ' ';
                pendingSpace = false;
            }
            if (cleaned.length >= MAX_SERVER_MESSAGE_CHARS) {
                truncated = true;
                break;
            }
            cleaned += ch;
        }
    }
    if (!cleaned.length) return null;
    return truncated ? cleaned + '...' : cleaned;
}

function safeErrorCode(err) {
    if (!err || typeof err !== 'object') return null;
    const code = err.code != null ? String(err.code).trim() : '';
    return ERROR_CODE_RE.test(code) ? code : null;
}

function extractErrorPayload(buffer) {
    if (!Buffer.isBuffer(buffer) || !buffer.length || buffer.length > MAX_RESPONSE_BYTES) {
        return {businessCode: null, serverMessage: null};
    }
    let root;
    try {
        root = JSON.parse(buffer.toString('utf8'));
    } catch (e) {
        return {businessCode: null, serverMessage: null};
    }
    if (!root || typeof root !== 'object' || Array.isArray(root)) {
        return {businessCode: null, serverMessage: null};
    }
    const businessCode = typeof root.code === 'number' && Number.isSafeInteger(root.code) ? root.code : null;
    const serverMessage = typeof root.message === 'string' ? sanitizeServerMessage(root.message) : null;
    return {businessCode: businessCode, serverMessage: serverMessage};
}

function formatDiagnostic(info) {
    if (!info || !info.category) return '';
    let out = 'category=' + info.category;
    if (info.httpStatus != null) out += ' httpStatus=' + info.httpStatus;
    if (info.businessCode != null) out += ' businessCode=' + info.businessCode;
    if (info.requestId != null) out += ' requestId=' + info.requestId;
    if (info.cause != null) out += ' cause=' + info.cause;
    if (info.serverMessage != null) out += ' msg=' + info.serverMessage;
    return out;
}

function makeFailure(fields) {
    const detail = {
        ok: false,
        category: fields.category || 'NETWORK',
        httpStatus: fields.httpStatus != null ? fields.httpStatus : null,
        businessCode: fields.businessCode != null ? fields.businessCode : null,
        requestId: fields.requestId != null ? fields.requestId : null,
        serverMessage: fields.serverMessage != null ? fields.serverMessage : null,
        cause: fields.cause != null ? fields.cause : null
    };
    detail.summary = formatDiagnostic(detail);
    return detail;
}

function notifyError(handler, detail) {
    if (typeof handler !== 'function' || !detail) return;
    try {
        handler(detail);
    } catch (e) {
        // 诊断回调失败不得影响调用方主流程。
    }
}

function sign(secret, method, path, appId, timestamp, nonce, body) {
    const mac = crypto.createHmac('sha256', Buffer.from(String(secret), 'utf8'));
    mac.update('HITALK-HMAC-SHA256\n' + method + '\n' + path + '\n' + appId + '\n' + timestamp + '\n' + nonce + '\n', 'utf8');
    mac.update(body);
    return mac.digest('hex');
}

function fail(status, message) {
    return {ok: false, status: status, message: message};
}

function verify(secret, method, path, appId, timestamp, nonce, signature, body, nowSeconds) {
    if (!secret || !String(secret).trim()) return fail(401, '签名不合法');
    if (method !== 'POST' || !path || path.indexOf('?') >= 0 || path.indexOf('#') >= 0) return fail(400, '请求参数不合法');
    if (!isValidAppId(appId || '')) return fail(400, '请求参数不合法');
    if (!/^[0-9a-f]{16}$/.test(nonce || '') || !/^[0-9a-f]{64}$/.test(signature || '')) return fail(401, '签名不合法');
    if (!/^(0|[1-9][0-9]*)$/.test(timestamp || '')) return fail(401, '签名不合法');
    const stamp = Number(timestamp);
    const now = nowSeconds == null ? Math.floor(Date.now() / 1000) : nowSeconds;
    if (Math.abs(now - stamp) > WINDOW_SECONDS) return fail(401, '签名不合法');
    if (!Buffer.isBuffer(body) || body.length > MAX_BODY) return fail(400, '请求参数不合法');
    const expected = sign(secret, method, path, appId, timestamp, nonce, body);
    const a = Buffer.from(expected, 'utf8');
    const b = Buffer.from(signature, 'utf8');
    if (a.length !== b.length || !crypto.timingSafeEqual(a, b)) return fail(401, '签名不合法');
    return {ok: true};
}

function resolveRuntime(config, isProduct, servicePath) {
    config = config || {};
    const env = isProduct ? 'prod' : 'test';
    const base = config.sdk_url ? String(config.sdk_url).trim() : '';
    const secret = config.sdk_secret ? String(config.sdk_secret) : '';
    if (!base || !secret || !secret.trim()) throw new Error('缺少中台配置');
    // 先检查原始路径，避免 URL 解析器规范化掉 ../ 或 ./ 后绕过检查。
    const parts = /^https?:\/\/[^/@]+(\/.*)?$/i.exec(base);
    const pathname = (parts && parts[1]) || '';
    if (!parts || /[\\\s?#]/.test(base) || /\.\.|\/\.\/|\/\.$|%(?:2e|2f|5c)/i.test(pathname)) {
        throw new Error('sdk_url不合法');
    }
    const parsed = new URL(base);
    // 签名与请求必须使用完全相同的路径，不接受用户信息或隐式路径改写。
    if (!parsed.hostname || parsed.username || parsed.password || parsed.search || parsed.hash ||
        parsed.pathname !== (pathname || '/')) throw new Error('sdk_url不合法');
    const prefix = pathname.replace(/\/+$/, '');
    const path = servicePath ? prefix + servicePath + '/' + env : prefix;
    return {
        protocol: parsed.protocol,
        hostname: parsed.hostname.replace(/^\[|\]$/g, ''),
        port: parsed.port,
        prefix: prefix,
        env: env,
        secret: secret,
        path: path
    };
}

// 独立 HTTP/HTTPS 客户端：校验证书、严格要求 HTTP 200、限制响应大小、支持硬超时和取消，仅产出安全诊断摘要。
function postJsonDetailed(options, raw) {
    return new Promise(function (resolve) {
        let request;
        let response;
        let timer;
        let settled = false;
        const signal = options.signal;
        function finish(value, cancel) {
            if (settled) return;
            settled = true;
            clearTimeout(timer);
            if (signal) signal.removeEventListener('abort', onAbort);
            if (cancel) {
                if (response) response.destroy();
                if (request) request.destroy();
            }
            resolve(value);
        }
        function onAbort() {
            finish(makeFailure({category: 'ABORTED'}), true);
        }
        function onTimeout() {
            finish(makeFailure({category: 'TIMEOUT'}), true);
        }
        if (signal && signal.aborted) {
            return finish(makeFailure({category: 'ABORTED'}), false);
        }
        if (signal) signal.addEventListener('abort', onAbort, {once: true});
        timer = setTimeout(onTimeout, options.timeout);
        try {
            const client = options.protocol === 'https:' ? https : http;
            request = client.request({
                hostname: options.hostname,
                port: options.port,
                path: options.path,
                method: 'POST',
                rejectUnauthorized: true,
                headers: Object.assign({}, options.headers, {
                    'Content-Type': 'application/json; charset=utf-8',
                    'Content-Length': raw.length
                })
            }, function (res) {
                response = res;
                const statusCode = res.statusCode;
                const isOkStatus = statusCode === 200;
                const requestId = sanitizeRequestId(res.headers && res.headers['x-request-id']);
                function failHttp(payload) {
                    return makeFailure({
                        category: 'HTTP',
                        httpStatus: statusCode,
                        businessCode: payload ? payload.businessCode : null,
                        requestId: requestId,
                        serverMessage: payload ? payload.serverMessage : null
                    });
                }
                res.on('error', function (err) {
                    if (!isOkStatus) return finish(failHttp(null), true);
                    finish(makeFailure({category: 'NETWORK', requestId: requestId, cause: safeErrorCode(err)}), true);
                });
                res.on('aborted', function () {
                    if (!isOkStatus) return finish(failHttp(null), true);
                    finish(makeFailure({category: 'NETWORK', requestId: requestId, cause: 'CONNECTION_CLOSED'}), true);
                });
                res.on('close', function () {
                    if (!res.complete) {
                        if (!isOkStatus) return finish(failHttp(null), true);
                        finish(makeFailure({category: 'NETWORK', requestId: requestId, cause: 'CONNECTION_CLOSED'}), true);
                    }
                });
                if (settled) {
                    res.destroy();
                    return;
                }
                const chunks = [];
                let size = 0;
                res.on('data', function (chunk) {
                    if (settled) return;
                    size += chunk.length;
                    if (size > MAX_RESPONSE_BYTES) {
                        if (!isOkStatus) return finish(failHttp(null), true);
                        return finish(makeFailure({
                            category: 'INVALID_RESPONSE',
                            httpStatus: 200,
                            requestId: requestId
                        }), true);
                    }
                    chunks.push(chunk);
                });
                res.on('end', function () {
                    if (settled) return;
                    if (!res.complete) {
                        if (!isOkStatus) return finish(failHttp(null), true);
                        return finish(makeFailure({
                            category: 'NETWORK',
                            requestId: requestId,
                            cause: 'CONNECTION_CLOSED'
                        }), true);
                    }
                    const buffer = Buffer.concat(chunks);
                    if (!isOkStatus) {
                        return finish(failHttp(extractErrorPayload(buffer)), false);
                    }
                    let value;
                    try {
                        value = JSON.parse(buffer.toString('utf8'));
                    } catch (e) {
                        return finish(makeFailure({
                            category: 'INVALID_RESPONSE',
                            httpStatus: 200,
                            requestId: requestId
                        }), false);
                    }
                    finish({ok: true, status: 200, requestId: requestId, value: value}, false);
                });
            });
            request.on('error', function (err) {
                finish(makeFailure({category: 'NETWORK', cause: safeErrorCode(err)}), true);
            });
            request.on('close', function () {
                if (!response) {
                    finish(makeFailure({category: 'NETWORK', cause: 'CONNECTION_CLOSED'}), true);
                }
            });
            request.end(raw);
        } catch (e) {
            finish(makeFailure({category: 'NETWORK', cause: safeErrorCode(e)}), true);
        }
    });
}

async function postJson(options, raw) {
    const result = await postJsonDetailed(options, raw);
    return result && result.ok ? result.value : null;
}

function confirmed(result) {
    return !!result && typeof result === 'object' && !Array.isArray(result) &&
        result.code === 0 && result.data === true;
}

function evaluateConfirmation(transportResult) {
    if (!transportResult || !transportResult.ok) {
        return transportResult || makeFailure({category: 'NETWORK'});
    }
    const value = transportResult.value;
    const requestId = transportResult.requestId != null ? transportResult.requestId : null;
    if (confirmed(value)) {
        return {ok: true, requestId: requestId};
    }
    if (value && typeof value === 'object' && !Array.isArray(value) &&
        typeof value.code === 'number' && Number.isSafeInteger(value.code) && value.code !== 0) {
        return makeFailure({
            category: 'BUSINESS',
            httpStatus: 200,
            businessCode: value.code,
            requestId: requestId,
            serverMessage: typeof value.message === 'string' ? sanitizeServerMessage(value.message) : null
        });
    }
    return makeFailure({
        category: 'INVALID_RESPONSE',
        httpStatus: 200,
        requestId: requestId
    });
}

async function postSignedJsonDetailed(runtime, path, appId, payloadOrRaw, options) {
    const raw = Buffer.isBuffer(payloadOrRaw)
        ? payloadOrRaw
        : Buffer.from(JSON.stringify(payloadOrRaw), 'utf8');
    const timestamp = String(Math.floor(Date.now() / 1000));
    const nonce = crypto.randomBytes(8).toString('hex');
    const requestOptions = {
        protocol: runtime.protocol,
        hostname: runtime.hostname,
        port: runtime.port,
        path: path,
        timeout: (options && options.timeout) || DEFAULT_TIMEOUT_MS,
        headers: {
            'x-app-id': appId,
            'x-timestamp': timestamp,
            'x-nonce': nonce,
            'x-signature': sign(runtime.secret, 'POST', path, appId, timestamp, nonce, raw)
        },
        signal: options && options.signal
    };
    if (options && typeof options.postJsonDetailed === 'function') {
        try {
            const detailed = await options.postJsonDetailed(requestOptions, raw);
            return detailed || makeFailure({category: 'NETWORK'});
        } catch (e) {
            return makeFailure({category: 'NETWORK', cause: safeErrorCode(e)});
        }
    }
    if (options && typeof options.postJson === 'function') {
        try {
            const value = await options.postJson(requestOptions, raw);
            if (value == null) return makeFailure({category: 'NETWORK'});
            return {ok: true, status: 200, requestId: null, value: value};
        } catch (e) {
            return makeFailure({category: 'NETWORK', cause: safeErrorCode(e)});
        }
    }
    return postJsonDetailed(requestOptions, raw);
}

async function checkUser(input, dependencies) {
    const onError = (input && input.onError) || (dependencies && dependencies.onError);
    const appId = input && input.appId != null ? String(input.appId) : '';
    const openId = input && input.openId != null ? String(input.openId) : '';
    if (!input || !isValidAppId(appId) || !openId || openId.length > 256) {
        notifyError(onError, makeFailure({category: 'INVALID_INPUT', cause: 'INVALID_PARAMS'}));
        return false;
    }
    let runtime;
    try {
        runtime = resolveRuntime(input.config, input.isProduct, '/api/service/user/check');
    } catch (e) {
        notifyError(onError, makeFailure({category: 'UNCONFIGURED', cause: 'INVALID_CONFIG'}));
        return false;
    }
    try {
        const transport = await postSignedJsonDetailed(runtime, runtime.path, appId,
            Buffer.from(JSON.stringify({open_id: openId}), 'utf8'), {
                postJsonDetailed: dependencies && dependencies.postJsonDetailed,
                postJson: dependencies && dependencies.postJson,
                signal: input.signal,
                timeout: DEFAULT_TIMEOUT_MS
            });
        const outcome = evaluateConfirmation(transport);
        if (!outcome.ok) notifyError(onError, outcome);
        return outcome.ok;
    } catch (e) {
        notifyError(onError, makeFailure({category: 'NETWORK', cause: safeErrorCode(e)}));
        return false;
    }
}

async function postEventDetailed(runtime, appId, event, dependencies) {
    const normalizedAppId = appId != null ? String(appId) : '';
    if (!runtime || !isValidAppId(normalizedAppId) ||
        !event || typeof event !== 'object' || Array.isArray(event)) {
        return makeFailure({category: 'INVALID_INPUT', cause: 'INVALID_PARAMS'});
    }
    let raw;
    try {
        raw = Buffer.from(JSON.stringify(event), 'utf8');
    } catch (e) {
        return makeFailure({category: 'INVALID_INPUT', cause: 'INVALID_JSON'});
    }
    if (raw.length > MAX_EVENT_BODY_BYTES) {
        return makeFailure({category: 'INVALID_INPUT', cause: 'BODY_TOO_LARGE'});
    }
    try {
        const path = runtime.prefix + '/api/service/events/' + runtime.env;
        const transport = await postSignedJsonDetailed(runtime, path, normalizedAppId, raw, {
            postJsonDetailed: dependencies && dependencies.postJsonDetailed,
            postJson: dependencies && dependencies.postJson,
            timeout: DEFAULT_TIMEOUT_MS
        });
        return evaluateConfirmation(transport);
    } catch (e) {
        return makeFailure({category: 'NETWORK', cause: safeErrorCode(e)});
    }
}

async function postEvent(runtime, appId, event, dependencies) {
    const result = await postEventDetailed(runtime, appId, event, dependencies);
    if (!result.ok) {
        notifyError(dependencies && dependencies.onError, result);
    }
    return result.ok;
}

function createEventReporter(config, isProduct, options) {
    options = options || {};
    const warn = typeof options.warn === 'function' ? options.warn : function () {};
    const label = options.label != null ? String(options.label) : '[sdk-event]';
    const maxInFlight = options.maxInFlight > 0 ? options.maxInFlight : DEFAULT_MAX_IN_FLIGHT;
    const warnIntervalMs = options.warnIntervalMs >= 0 ? options.warnIntervalMs : DEFAULT_WARN_INTERVAL_MS;
    const send = typeof options.send === 'function' ? options.send : postEventDetailed;
    let runtime;
    try {
        runtime = resolveRuntime(config, isProduct);
    } catch (e) {
        runtime = undefined;
    }
    let inFlight = 0;
    let lastWarning = 0;
    function warning(reason) {
        const now = Date.now();
        if (now - lastWarning < warnIntervalMs) return;
        lastWarning = now;
        try {
            warn(label + reason);
        } catch (e) {
            // 日志失败不得影响调用方。
        }
    }
    async function report(appId, event) {
        if (!runtime) {
            warning('缺少有效配置，已跳过');
            return false;
        }
        const normalizedAppId = appId != null ? String(appId) : '';
        if (!isValidAppId(normalizedAppId) ||
            !event || typeof event !== 'object' || Array.isArray(event)) {
            return false;
        }
        if (inFlight >= maxInFlight) {
            warning('并发已满，已丢弃');
            return false;
        }
        inFlight++;
        let result;
        try {
            result = await send(runtime, normalizedAppId, event);
        } catch (e) {
            result = makeFailure({category: 'NETWORK', cause: safeErrorCode(e)});
        } finally {
            inFlight--;
        }
        if (result === true || (result && typeof result === 'object' && result.ok === true)) {
            return true;
        }
        const summary = result && typeof result === 'object' && typeof result.summary === 'string' && result.summary
            ? ' ' + result.summary : '';
        warning('失败' + summary);
        return false;
    }
    report.configured = !!runtime;
    return report;
}

function readObject(body) {
    if (!Buffer.isBuffer(body) || body.length === 0 || body.length > MAX_BODY) return fail(400, '请求参数不合法');
    let value;
    try {
        value = JSON.parse(body.toString('utf8'));
    } catch (e) {
        return fail(400, '请求参数不合法');
    }
    if (!value || typeof value !== 'object' || Array.isArray(value)) return fail(400, '请求参数不合法');
    return {ok: true, value: value};
}

function stringField(value, max) {
    if (typeof value !== 'string' || value.length > max) return null;
    return value;
}

function wholeNumber(value, min, max) {
    if (typeof value !== 'number' || !Number.isInteger(value) || value < min || value > max) return null;
    return value;
}

function parseRoleQuery(body) {
    const parsed = readObject(body);
    if (!parsed.ok) return parsed;
    const allowed = ['open_id', 'role_id', 'original_server_id', 'current_server_id', 'extension'];
    const input = {};
    const keys = Object.keys(parsed.value);
    for (let i = 0; i < keys.length; i++) {
        if (allowed.indexOf(keys[i]) < 0) return fail(400, '请求参数不合法');
        const max = keys[i] === 'extension' ? 2048 : 256;
        const value = stringField(parsed.value[keys[i]], max);
        if (value == null) return fail(400, '请求参数不合法');
        input[keys[i]] = value;
    }
    if (!input.open_id && !input.role_id && !input.original_server_id && !input.current_server_id) {
        return fail(400, '请求参数不合法');
    }
    return {ok: true, value: input};
}

function parseServerQuery(body) {
    const parsed = readObject(body);
    if (!parsed.ok) return parsed;
    const allowed = ['original_server_id', 'current_server_id', 'zonekey', 'page', 'page_size'];
    const input = {page: 1, page_size: 1000};
    const keys = Object.keys(parsed.value);
    for (let i = 0; i < keys.length; i++) {
        const key = keys[i];
        if (allowed.indexOf(key) < 0) return fail(400, '请求参数不合法');
        if (key === 'page' || key === 'page_size') {
            const max = key === 'page' ? 1000000 : 1000;
            const value = wholeNumber(parsed.value[key], 1, max);
            if (value == null) return fail(400, '请求参数不合法');
            input[key] = value;
        } else {
            const value = stringField(parsed.value[key], 256);
            if (value == null) return fail(400, '请求参数不合法');
            input[key] = value;
        }
    }
    if (!Object.prototype.hasOwnProperty.call(parsed.value, 'page')) return fail(400, '请求参数不合法');
    return {ok: true, value: input};
}

function parseRoleControl(body) {
    const parsed = readObject(body);
    if (!parsed.ok) return parsed;
    const allowed = ['type', 'server_id', 'open_id', 'role_id', 'role_name', 'ip', 'duration', 'describe', 'extension'];
    const input = {};
    const keys = Object.keys(parsed.value);
    for (let i = 0; i < keys.length; i++) {
        const key = keys[i];
        if (allowed.indexOf(key) < 0) return fail(400, '请求参数不合法');
        if (key === 'duration') {
            const value = wholeNumber(parsed.value[key], 0, 9007199254740991);
            if (value == null) return fail(400, '请求参数不合法');
            input.duration = value;
            continue;
        }
        const max = key === 'describe' || key === 'extension' ? 2048 : 256;
        const value = stringField(parsed.value[key], max);
        if (value == null) return fail(400, '请求参数不合法');
        input[key] = value;
    }
    if (['close', 'unClose', 'lock', 'unLock'].indexOf(input.type) < 0) return fail(400, '请求参数不合法');
    if ((input.type === 'close' || input.type === 'lock') && input.duration == null) return fail(400, '请求参数不合法');
    if (!input.open_id && !input.role_id && !input.role_name && !input.ip) return fail(400, '请求参数不合法');
    if (input.ip && !net.isIP(input.ip)) return fail(400, '请求参数不合法');
    return {ok: true, value: input};
}

function page(list, pageNo, pageSize) {
    const start = (pageNo - 1) * pageSize;
    return {total: list.length, list: list.slice(start, start + pageSize)};
}

module.exports = {
    VERSION: VERSION,
    isValidAppId: isValidAppId,
    sign: sign,
    verify: verify,
    resolveRuntime: resolveRuntime,
    postJson: postJson,
    postJsonDetailed: postJsonDetailed,
    confirmed: confirmed,
    checkUser: checkUser,
    postEvent: postEvent,
    postEventDetailed: postEventDetailed,
    createEventReporter: createEventReporter,
    formatDiagnostic: formatDiagnostic,
    sanitizeRequestId: sanitizeRequestId,
    sanitizeServerMessage: sanitizeServerMessage,
    parseRoleQuery: parseRoleQuery,
    parseServerQuery: parseServerQuery,
    parseRoleControl: parseRoleControl,
    page: page,
    MAX_BODY: MAX_BODY,
    MAX_RESPONSE_BYTES: MAX_RESPONSE_BYTES,
    MAX_EVENT_BODY_BYTES: MAX_EVENT_BODY_BYTES,
    WINDOW_SECONDS: WINDOW_SECONDS,
    DEFAULT_TIMEOUT_MS: DEFAULT_TIMEOUT_MS,
    DEFAULT_MAX_IN_FLIGHT: DEFAULT_MAX_IN_FLIGHT
};
