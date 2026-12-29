#!/usr/bin/env bash
set -euo pipefail
publish_started=$SECONDS

if [[ $# -ne 3 && $# -ne 5 && $# -ne 6 && $# -ne 7 ]]; then
    printf 'Usage: publish-remote.sh <target-directory> <archive> <sha256> [restart-flag service name:port,... [env-manifest.json]]\n' >&2
    exit 2
fi
root=$1
archive=$2
expected=$3
restart=${4:-0}
service=${5:-all}
plan=${6:--}
env_manifest=${7:-}
case "$service" in
    all|config-center|sdk-core|sdk-service|sdk-admin|analytics-service|analytics-web|admin) ;;
    *) printf 'Invalid service selector\n' >&2; exit 2 ;;
esac
[[ "$restart" == 0 || "$restart" == 1 ]] || { printf 'Invalid restart flag\n' >&2; exit 2; }
stage=$(dirname -- "$archive")
name=$(basename -- "$archive")
if [[ ! "$root" =~ ^/[A-Za-z0-9_/-]+$ || "$root" == / || "$root" == */ || "/$root/" == *'/../'* || "/$root/" == *'/./'* ]]; then
    printf 'Invalid target directory\n' >&2
    exit 2
fi
if [[ "$(dirname -- "$stage")" != "$root" || ! "$(basename -- "$stage")" =~ ^\.publish-[a-f0-9]{32}$ || ! "$name" =~ ^middle-platform-[A-Za-z0-9][A-Za-z0-9._-]*-linux-(amd64|arm64)\.tar\.gz$ || ! "$expected" =~ ^[a-f0-9]{64}$ ]]; then
    printf 'Invalid upload arguments\n' >&2
    exit 2
fi
for command in sha256sum tar find mktemp cp mv chmod mkdir uname flock cmp stat awk; do
    command -v "$command" >/dev/null || { printf 'Required command not found: %s\n' "$command" >&2; exit 1; }
done
if [[ ! -d "$root" || -L "$root" ]]; then
    printf 'Target directory must exist and must not be a symlink: %s\n' "$root" >&2
    exit 1
fi
if [[ -L "$root/.publish.lock" ]]; then
    printf 'Refusing symlinked publish lock: %s\n' "$root/.publish.lock" >&2
    exit 1
fi
exec 9>"$root/.publish.lock"
flock -n 9 || { printf 'Another deployment is already running for %s\n' "$root" >&2; exit 1; }
actual=$(sha256sum -- "$archive")
if [[ "${actual%% *}" != "$expected" ]]; then
    printf 'SHA-256 mismatch; application files were not changed\n' >&2
    exit 1
fi
case "$(uname -m):$name" in
    x86_64:*-linux-amd64.tar.gz|aarch64:*-linux-arm64.tar.gz) ;;
    *) printf 'Package architecture does not match the server\n' >&2; exit 1 ;;
esac

# Optional manifest-driven deployment mode (Python 2.7+ or 3+ compatible; no jq required).
manifest_name=''
manifest_mode=''
declare -A manifest_components=()
manifest_programs=()
manifest_binaries=()
manifest_ports=()
manifest_groups=()
manifest_drains=()
manifest_hosts=()
if [[ -n "$env_manifest" ]]; then
    if [[ ! -f "$env_manifest" || -L "$env_manifest" ]]; then
        printf 'Invalid or symlinked env manifest: %s\n' "$env_manifest" >&2
        exit 2
    fi
    pybin=''
    for candidate in python3 python; do
        if command -v "$candidate" >/dev/null 2>&1 && "$candidate" -c 'import json' >/dev/null 2>&1; then
            pybin=$candidate
            break
        fi
    done
    if [[ -z "$pybin" ]]; then
        printf 'Env manifest requires a working python3 or python\n' >&2
        exit 1
    fi
    manifest_parsed=$("$pybin" -c '
import json, re, sys

ALLOWED_COMPONENTS = set([
    "config-center",
    "sdk-core",
    "sdk-service",
    "sdk-admin",
    "analytics-service",
    "analytics-backfill",
    "admin",
    "analytics-web",
])
ALLOWED_BINARIES = ALLOWED_COMPONENTS - set(["admin", "analytics-web"])
ALLOWED_GROUPS = set(["none", "config-center", "sdk-core", "sdk-service", "sdk-admin", "analytics-service"])
SAFE_NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_-]*$")
SAFE_PROGRAM = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_.:-]*$")
SAFE_HOST = re.compile(r"^[A-Za-z0-9][A-Za-z0-9.-]*$")

def fail(msg):
    sys.stderr.write("Invalid env manifest: %s\n" % msg)
    sys.exit(2)

raw = sys.stdin.buffer.read() if hasattr(sys.stdin, "buffer") else sys.stdin.read()
if not isinstance(raw, bytes):
    raw = raw.encode("utf-8")
try:
    data = json.loads(raw.decode("utf-8"))
except Exception as exc:
    fail(str(exc))

if not isinstance(data, dict):
    fail("root must be an object")

name = data.get("name")
mode = data.get("mode")
components = data.get("components")
instances = data.get("instances")

if not isinstance(name, (str, type(u""))) or not SAFE_NAME.match(name):
    fail("invalid name")
if mode not in ("simple", "rolling"):
    fail("mode must be simple or rolling")
if not isinstance(components, list) or not components:
    fail("components must be a non-empty list")
comp_set = set()
for comp in components:
    if not isinstance(comp, (str, type(u""))) or comp not in ALLOWED_COMPONENTS:
        fail("unsupported component: %r" % (comp,))
    comp_set.add(comp)

if not isinstance(instances, list):
    fail("instances must be a list")

seen_programs = set()
lines = ["META\t%s\t%s" % (name, mode)]
for comp in sorted(comp_set):
    lines.append("COMP\t%s" % comp)

for inst in instances:
    if not isinstance(inst, dict):
        fail("instance must be an object")
    program = inst.get("program")
    binary = inst.get("binary")
    port = inst.get("port")
    group = inst.get("group", "none")
    drain = inst.get("drain", False)
    host = inst.get("host", "127.0.0.1")
    if not isinstance(program, (str, type(u""))) or not SAFE_PROGRAM.match(program):
        fail("invalid program: %r" % (program,))
    if program in seen_programs:
        fail("duplicate program: %s" % program)
    seen_programs.add(program)
    if not isinstance(binary, (str, type(u""))) or binary not in ALLOWED_BINARIES or binary not in comp_set:
        fail("invalid binary for component set: %r" % (binary,))
    if not isinstance(port, int) or isinstance(port, bool) or port < 1 or port > 65535:
        fail("invalid port: %r" % (port,))
    if not isinstance(group, (str, type(u""))) or group not in ALLOWED_GROUPS:
        fail("invalid group: %r" % (group,))
    if not isinstance(drain, bool):
        fail("drain must be boolean")
    if not isinstance(host, (str, type(u""))) or not SAFE_HOST.match(host):
        fail("invalid host: %r" % (host,))
    if mode == "simple":
        drain = False
        group = "none"
    if drain and group == "none":
        fail("drain=true requires a non-none upstream group for %s" % program)
    lines.append("INST\t%s\t%s\t%d\t%s\t%d\t%s" % (program, binary, port, group, 1 if drain else 0, host))

sys.stdout.write("\n".join(lines) + "\n")
' < "$env_manifest") || exit $?
    manifest_parsed=${manifest_parsed//$'\r'/}
    while IFS=$'\t' read -r tag f1 f2 f3 f4 f5 f6; do
        case "$tag" in
            META)
                manifest_name=$f1
                manifest_mode=$f2
                ;;
            COMP)
                manifest_components["$f1"]=1
                ;;
            INST)
                manifest_programs+=("$f1")
                manifest_binaries+=("$f2")
                manifest_ports+=("$f3")
                manifest_groups+=("$f4")
                manifest_drains+=("$f5")
                manifest_hosts+=("${f6:-127.0.0.1}")
                ;;
        esac
    done <<< "$manifest_parsed"
    printf 'Using env manifest: %s (mode=%s)\n' "$manifest_name" "$manifest_mode"
fi

# Exact Supervisor RUNNING check (avoids regex metacharacters in group:program names).
supervisor_is_running() {
    local target_proc=$1
    supervisorctl status "$target_proc" | awk -v p="$target_proc" '$1 == p && $2 == "RUNNING" { ok=1 } END { exit !ok }'
}
supervisor_running_pid() {
    local target_proc=$1
    supervisorctl status "$target_proc" | awk -v p="$target_proc" '$1 == p && $2 == "RUNNING" && $3 == "pid" { gsub(",", "", $4); if ($4 ~ /^[1-9][0-9]*$/) { print $4; ok=1 } } END { exit !ok }'
}

tar -tzf "$archive" > "$stage/entries"
while IFS= read -r entry; do
    case "$entry" in
        bin/|bin/*|admin/|admin/*|analytics-web/|analytics-web/*|sql/|sql/*|clickhouse/|clickhouse/*) ;;
        *) printf 'Unexpected archive entry: %s\n' "$entry" >&2; exit 1 ;;
    esac
    if [[ "/$entry/" == *'/../'* || "/$entry/" == *'/./'* ]]; then
        printf 'Unsafe archive path: %s\n' "$entry" >&2
        exit 1
    fi
done < "$stage/entries"
# package.ps1 生成的归档只允许包含普通文件和目录。
tar -tvzf "$archive" > "$stage/types"
while IFS= read -r entry; do
    case "${entry:0:1}" in
        -|d) ;;
        *) printf 'Archive contains a link or special file\n' >&2; exit 1 ;;
    esac
done < "$stage/types"
mkdir -- "$stage/unpacked"
tar --no-same-owner -xzpf "$archive" -C "$stage/unpacked"

ALL_BINARIES=(config-center sdk-core sdk-service sdk-admin analytics-service analytics-backfill)
CORE_BINARIES=(config-center sdk-core sdk-service sdk-admin)
has_binary=0
for binary in "${ALL_BINARIES[@]}"; do
    if [[ -e "$stage/unpacked/bin/$binary" ]]; then
        if [[ ! -f "$stage/unpacked/bin/$binary" || ! -x "$stage/unpacked/bin/$binary" ]]; then
            printf 'Missing or non-executable binary: %s\n' "$binary" >&2
            exit 1
        fi
        has_binary=1
    fi
done

if [[ -n "$env_manifest" ]]; then
    # Manifest-driven validation: ensure every required enabled component is present in the archive.
    if [[ "$service" == all ]]; then
        for binary in "${ALL_BINARIES[@]}"; do
            if [[ -n "${manifest_components[$binary]:-}" && ! -x "$stage/unpacked/bin/$binary" ]]; then
                printf 'Archive is missing binary required by env %s: %s\n' "$manifest_name" "$binary" >&2
                exit 1
            fi
        done
    elif [[ "$service" == analytics-service ]]; then
        if [[ -n "${manifest_components[analytics-service]:-}" && ! -x "$stage/unpacked/bin/analytics-service" ]]; then
            printf 'Selected service executable is missing: analytics-service\n' >&2
            exit 1
        fi
    elif [[ "$service" == admin ]]; then
        if [[ $has_binary -ne 0 ]]; then
            printf 'Admin-only package must not contain binaries\n' >&2
            exit 1
        fi
        if [[ ! -f "$stage/unpacked/admin/index.html" ]]; then
            printf 'Admin-only package must contain index.html\n' >&2
            exit 1
        fi
    elif [[ "$service" == analytics-web ]]; then
        if [[ $has_binary -ne 0 ]]; then
            printf 'Analytics-web-only package must not contain binaries\n' >&2
            exit 1
        fi
        if [[ ! -f "$stage/unpacked/analytics-web/index.html" ]]; then
            printf 'Analytics-web-only package must contain index.html\n' >&2
            exit 1
        fi
    else
        if [[ -n "${manifest_components[$service]:-}" && ! -x "$stage/unpacked/bin/$service" ]]; then
            printf 'Selected service executable is missing: %s\n' "$service" >&2
            exit 1
        fi
        for binary in "${ALL_BINARIES[@]}"; do
            if [[ "$binary" != "$service" && -e "$stage/unpacked/bin/$binary" ]]; then
                printf 'Unexpected binary for selected service: %s\n' "$binary" >&2
                exit 1
            fi
        done
    fi
else
    # Legacy validation (without env manifest) keeps existing behavior intact.
    for binary in "${CORE_BINARIES[@]}"; do
        if [[ "$service" == all && ! -x "$stage/unpacked/bin/$binary" ]]; then
            printf 'Full package is missing binary: %s\n' "$binary" >&2
            exit 1
        fi
        if [[ "$service" != all && "$service" != "$binary" && "$service" != analytics-service && -e "$stage/unpacked/bin/$binary" ]]; then
            printf 'Unexpected binary for selected service: %s\n' "$binary" >&2
            exit 1
        fi
    done
    if [[ "$service" != all && "$service" != admin && "$service" != analytics-web && ! -x "$stage/unpacked/bin/$service" ]]; then
        printf 'Selected service executable is missing\n' >&2
        exit 1
    fi
    if [[ "$service" == admin && $has_binary -ne 0 ]]; then
        printf 'Admin-only package must not contain binaries\n' >&2
        exit 1
    fi
    if [[ "$service" == admin && ! -f "$stage/unpacked/admin/index.html" ]]; then
        printf 'Admin-only package must contain index.html\n' >&2
        exit 1
    fi
    if [[ "$service" == analytics-web && $has_binary -ne 0 ]]; then
        printf 'Analytics-web-only package must not contain binaries\n' >&2
        exit 1
    fi
    if [[ "$service" == analytics-web && ! -f "$stage/unpacked/analytics-web/index.html" ]]; then
        printf 'Analytics-web-only package must contain index.html\n' >&2
        exit 1
    fi
fi

if [[ -d "$stage/unpacked/admin" && ! -f "$stage/unpacked/admin/index.html" ]]; then
    printf 'Missing admin/index.html\n' >&2
    exit 1
fi
if [[ -d "$stage/unpacked/analytics-web" && ! -f "$stage/unpacked/analytics-web/index.html" ]]; then
    printf 'Missing analytics-web/index.html\n' >&2
    exit 1
fi

# Determine whether a given archive file should be installed on this target.
should_install_file() {
    local rel=$1
    if [[ -z "$env_manifest" ]]; then
        return 0
    fi
    case "$rel" in
        bin/*)
            local bin_name=${rel#bin/}
            [[ -n "${manifest_components[$bin_name]:-}" ]]
            ;;
        admin/*)
            [[ -n "${manifest_components[admin]:-}" ]]
            ;;
        analytics-web/*)
            [[ -n "${manifest_components[analytics-web]:-}" ]]
            ;;
        sql/*|clickhouse/*)
            return 0
            ;;
        *)
            return 1
            ;;
    esac
}

# 拒绝目标路径中的符号链接，避免意外写入配置或日志目录。
ensure_directory() {
    local path=$root part relative=$1
    IFS='/' read -r -a parts <<< "${root#/}/$relative"
    path=''
    for part in "${parts[@]}"; do
        [[ -n "$part" ]] || continue
        path="$path/$part"
        if [[ -L "$path" ]]; then
            printf 'Refusing symlinked destination directory: %s\n' "$path" >&2
            return 1
        fi
        mkdir -p -- "$path"
    done
}
find "$stage/unpacked" -type f -print0 > "$stage/files"
# 替换应用文件前，先检查并创建所有目标目录。
ensure_directory packages
while IFS= read -r -d '' source; do
    relative=${source#"$stage/unpacked/"}
    if ! should_install_file "$relative"; then
        continue
    fi
    ensure_directory "$(dirname -- "$relative")"
done < "$stage/files"

# 替换应用文件前，验证所有待重启的 Supervisor 实例。
programs=()
binaries=()
ports=()
groups=()
drains=()
hosts=()
batch_capable=0
batch_peers=()
is_frontend_only=0
if [[ "$service" == admin || "$service" == analytics-web ]]; then
    is_frontend_only=1
fi
if [[ "$restart" == 1 && "$is_frontend_only" == 0 ]]; then
    for command in supervisorctl curl grep sleep; do
        command -v "$command" >/dev/null || { printf 'Required command not found: %s\n' "$command" >&2; exit 1; }
    done
    if [[ -n "$env_manifest" ]]; then
        for idx in "${!manifest_programs[@]}"; do
            m_prog=${manifest_programs[$idx]}
            m_bin=${manifest_binaries[$idx]}
            m_port=${manifest_ports[$idx]}
            m_group=${manifest_groups[$idx]}
            m_drain=${manifest_drains[$idx]}
            m_host=${manifest_hosts[$idx]}
            if [[ "$service" == all || "$m_bin" == "$service" ]]; then
                programs+=("$m_prog")
                binaries+=("$m_bin")
                ports+=("$m_port")
                groups+=("$m_group")
                drains+=("$m_drain")
                hosts+=("$m_host")
            fi
        done
        if [[ ${#programs[@]} -eq 0 ]]; then
            printf 'Component %s has no running instances in env %s; skipping restart.\n' "$service" "$manifest_name"
        fi
    else
        # Server-local legacy deployment supplies 'auto'; Windows publishing keeps its explicit plan.
        if [[ "$plan" == auto ]]; then
            case "$service" in
                all)
                    plan='config-center-1:8201,config-center-2:8202,sdk-core-1:8211,sdk-core-2:8212,sdk-service-1:8221,sdk-service-2:8222,sdk-service-3:8223,sdk-service-4:8224,sdk-admin-1:8231'
                    ;;
                config-center) plan='config-center-1:8201,config-center-2:8202' ;;
                sdk-core) plan='sdk-core-1:8211,sdk-core-2:8212' ;;
                sdk-service) plan='sdk-service-1:8221,sdk-service-2:8222,sdk-service-3:8223,sdk-service-4:8224' ;;
                sdk-admin) plan='sdk-admin-1:8231' ;;
                analytics-service) plan='analytics-service:8251' ;;
            esac
        fi
        if [[ -z "$plan" || "$plan" == "-" || ${#plan} -gt 4096 ]]; then
            printf 'Missing or oversized Supervisor restart plan; no application files were changed\n' >&2
            exit 1
        fi
        declare -A seen=()
        IFS=',' read -r -a requested <<< "$plan"
        for entry in "${requested[@]}"; do
            if [[ ! "$entry" =~ ^(config-center|sdk-core|sdk-service|sdk-admin|analytics-service)(-[1-9][0-9]*)?:([0-9]{1,5})$ ]]; then
                printf 'Invalid Supervisor plan entry: %s\n' "$entry" >&2
                exit 1
            fi
            module="${BASH_REMATCH[1]}"
            program="${module}${BASH_REMATCH[2]:-}"
            port="${BASH_REMATCH[3]}"
            if [[ "$service" != all && "$module" != "$service" ]]; then
                printf 'Supervisor plan entry outside selected service: %s\n' "$program" >&2
                exit 1
            fi
            case "$program:$port" in
                config-center-1:8201|config-center-2:8202) group=config-center; drain=1; sup_proc="$group:$program" ;;
                sdk-core-1:8211|sdk-core-2:8212) group=sdk-core; drain=1; sup_proc="$group:$program" ;;
                sdk-service-1:8221|sdk-service-2:8222|sdk-service-3:8223|sdk-service-4:8224) group=sdk-service; drain=1; sup_proc="$group:$program" ;;
                sdk-admin-1:8231) group=sdk-admin; drain=0; sup_proc="$group:$program" ;;
                analytics-service:8251) group=none; drain=0; sup_proc="$program" ;;
                *) printf 'Supervisor process and health port do not match: %s:%s\n' "$program" "$port" >&2; exit 1 ;;
            esac
            if [[ -n "${seen[$program]:-}" ]]; then
                printf 'Duplicate Supervisor process in plan: %s\n' "$program" >&2
                exit 1
            fi
            seen["$program"]=1
            programs+=("$sup_proc")
            binaries+=("$module")
            ports+=("$((10#$port))")
            groups+=("$group")
            drains+=("$drain")
            hosts+=("127.0.0.1")
        done
        if [[ ${#programs[@]} -eq 0 ]]; then
            printf 'Empty Supervisor restart plan\n' >&2
            exit 1
        fi

        required=()
        case "$service" in
            all)
                required=(config-center-1 config-center-2
                    sdk-core-1 sdk-core-2
                    sdk-service-1 sdk-service-2 sdk-service-3 sdk-service-4
                    sdk-admin-1)
                ;;
            config-center) required=(config-center-1 config-center-2) ;;
            sdk-core) required=(sdk-core-1 sdk-core-2) ;;
            sdk-service) required=(sdk-service-1 sdk-service-2 sdk-service-3 sdk-service-4) ;;
            sdk-admin) required=(sdk-admin-1) ;;
            analytics-service) required=(analytics-service) ;;
        esac
        for required_program in "${required[@]}"; do
            if [[ -z "${seen[$required_program]:-}" ]]; then
                printf 'Incomplete Supervisor restart plan; missing %s\n' "$required_program" >&2
                exit 1
            fi
        done
    fi

    nginx_control="$root/ops/nginx/upstream-control.sh"
    run_nginx_control() {
        local action=$1 group=$2 port=$3 status
        if MIDDLE_PLATFORM_ROOT="$root" bash "$nginx_control" "$action" "$group" "$port"; then
            return 0
        else
            status=$?
            if [[ "$action" == validate || "$action" == recover ]]; then
                if [[ "$action" == validate ]]; then
                    printf 'Nginx upstream validation failed: %s port %s (exit %s); no application files were changed\n' "$group" "$port" "$status" >&2
                else
                    printf 'Nginx upstream recovery failed: %s port %s (exit %s); no application files were changed\n' "$group" "$port" "$status" >&2
                fi
            else
                printf 'Nginx upstream %s failed: %s port %s (exit %s); rollout stopped; inspect runtime upstream state\n' "$action" "$group" "$port" "$status" >&2
            fi
            exit "$status"
        fi
    }
    # 运维脚本独立维护，仅在有需要 upstream 控制的实例时检查。
    needs_nginx_control=0
    for index in "${!groups[@]}"; do
        if [[ "${groups[$index]}" != none ]]; then
            needs_nginx_control=1
            break
        fi
    done
    if [[ "$needs_nginx_control" -eq 1 ]]; then
        if [[ ! -f "$nginx_control" || ! -x "$nginx_control" || -L "$nginx_control" ]]; then
            printf 'Missing or unsafe Nginx upstream control helper: %s; no application files were changed\n' "$nginx_control" >&2
            exit 1
        fi
        # GNU grep on Windows otherwise strips CR in text mode.
        if grep -aUq -- $'\r$' "$nginx_control"; then
            printf 'Nginx upstream helper has CRLF line endings: %s; convert to LF; no application files were changed\n' "$nginx_control" >&2
            exit 1
        fi
        if ! bash -n "$nginx_control"; then
            printf 'Invalid Bash syntax in Nginx upstream helper: %s; no application files were changed\n' "$nginx_control" >&2
            exit 1
        fi
        # Older independently deployed helpers remain supported.
        if [[ "$(MIDDLE_PLATFORM_ROOT="$root" bash "$nginx_control" capabilities 2>/dev/null || true)" == batch-v1 ]]; then
            batch_capable=1
        fi
    fi

    # First check all selected instances before changing any upstream membership.
    recovery_indices=()
    for index in "${!programs[@]}"; do
        supervisor_process="${programs[$index]}"
        display_name="${supervisor_process#*:}"
        group="${groups[$index]}"
        port="${ports[$index]}"
        host="${hosts[$index]}"
        if ! supervisor_is_running "$supervisor_process"; then
            printf 'Supervisor program is unavailable or not RUNNING: %s; no application files were changed\n' "$supervisor_process" >&2
            exit 1
        fi
        if ! curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://$host:$port/health/ready"; then
            printf 'Instance is not Ready: %s on port %s; no application files were changed\n' "$display_name" "$port" >&2
            exit 1
        fi
        if [[ "$group" != none && "$batch_capable" -eq 1 ]]; then
            batch_peers+=("$group:$port")
        elif [[ "$group" != none ]]; then
            if validation_output=$(MIDDLE_PLATFORM_ROOT="$root" bash "$nginx_control" validate "$group" "$port"); then
                if [[ -n "$validation_output" ]]; then printf '%s\n' "$validation_output"; fi
            else
                validation_status=$?
                # Only the explicit, fully validated down result is recoverable.
                if [[ "$validation_status" -eq 3 && "$validation_output" == "UPSTREAM_DOWN $group $port" ]]; then
                    recovery_indices+=("$index")
                    printf 'Found drained instance: %s (port %s); health verification required before recovery\n' "$display_name" "$port"
                else
                    if [[ -n "$validation_output" ]]; then printf '%s\n' "$validation_output" >&2; fi
                    printf 'Nginx upstream validation failed: %s port %s (exit %s); no application files were changed\n' "$group" "$port" "$validation_status" >&2
                    exit "$validation_status"
                fi
            fi
        fi
    done

    if [[ "$batch_capable" -eq 1 && -n "${batch_peers[0]:-}" ]]; then
        validation_status=0
        validation_output=$(MIDDLE_PLATFORM_ROOT="$root" bash "$nginx_control" batch validate "${batch_peers[@]}") || validation_status=$?
        if [[ "$validation_status" -ne 0 && "$validation_status" -ne 3 ]]; then
            printf 'Nginx batch validation failed (exit %s); no application files were changed\n' "$validation_status" >&2
            exit 1
        fi
        down_count=0
        for index in "${!groups[@]}"; do
            group=${groups[$index]}
            port=${ports[$index]}
            display_name="${programs[$index]#*:}"
            [[ "$group" != none ]] || continue
            if grep -Fxq "UPSTREAM_DOWN $group $port" <<< "$validation_output"; then
                recovery_indices+=("$index")
                down_count=$((down_count + 1))
                printf 'Found drained instance: %s (port %s); health verification required before recovery\n' "$display_name" "$port"
            elif grep -Fxq "Validated $group upstream port $port" <<< "$validation_output"; then
                printf 'Validated %s upstream port %s\n' "$group" "$port"
            else
                printf 'Incomplete Nginx batch validation; no application files were changed\n' >&2
                exit 1
            fi
        done
        if [[ ( "$down_count" -gt 0 && "$validation_status" -ne 3 ) ||
              ( "$down_count" -eq 0 && "$validation_status" -ne 0 ) ]]; then
            printf 'Inconsistent Nginx batch validation; no application files were changed\n' >&2
            exit 1
        fi
    fi

    # The publish lock is held. Restore only explicitly selected, verified healthy peers.
    if [[ -n "${recovery_indices[0]:-}" ]]; then
        for index in "${recovery_indices[@]}"; do
            supervisor_process="${programs[$index]}"
            display_name="${supervisor_process#*:}"
            group="${groups[$index]}"
            port="${ports[$index]}"
            host="${hosts[$index]}"
            for attempt in 1 2 3; do
                if ! supervisor_is_running "$supervisor_process" ||
                   ! http_status=$(curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 -w '%{http_code}' "http://$host:$port/health/ready") ||
                   [[ "$http_status" != 200 ]]; then
                    printf 'Cannot recover %s on port %s: health check %s/3 failed; instance remains down; no application files were changed\n' "$display_name" "$port" "$attempt" >&2
                    exit 1
                fi
                if [[ "$attempt" -lt 3 ]]; then sleep 2; fi
            done
            run_nginx_control recover "$group" "$port"
            run_nginx_control validate "$group" "$port"
            printf 'Recovered %s to Nginx traffic before rollout (port %s)\n' "$display_name" "$port"
        done
    fi
fi

printf 'Preflight duration: %ss\n' "$((SECONDS - publish_started))"
install_started=$SECONDS
temporary=''
trap 'if [[ -n "$temporary" ]]; then rm -f -- "$temporary"; fi' EXIT
while IFS= read -r -d '' source; do
    relative=${source#"$stage/unpacked/"}
    if ! should_install_file "$relative"; then
        printf 'Skipped %s (not enabled in env %s)\n' "$relative" "$manifest_name"
        continue
    fi
    target="$root/$relative"
    if [[ ( "$relative" == admin/config.js || "$relative" == analytics-web/config.js ) && ( -e "$target" || -L "$target" ) ]]; then
        printf 'Preserved %s\n' "$relative"
        continue
    fi
    # 同内容、同权限的普通文件无需覆盖；禁止跟随目标符号链接。
    if [[ -f "$target" && ! -L "$target" ]] &&
       cmp -s -- "$source" "$target" &&
       [[ "$(stat -c %a -- "$source")" == "$(stat -c %a -- "$target")" ]]; then
        printf 'Unchanged %s\n' "$relative"
        continue
    fi
    temporary=$(mktemp "$(dirname -- "$target")/.publish-file-XXXXXXXX")
    cp -p -- "$source" "$temporary"
    # 使用同目录原子重命名，避免直接覆盖运行中的可执行文件。
    mv -fT -- "$temporary" "$target"
    temporary=''
    printf 'Updated %s\n' "$relative"
done < "$stage/files"
printf 'File update duration: %ss\n' "$((SECONDS - install_started))"
rollout_started=$SECONDS

# 不根据磁盘上的 bin 或上次发布记录猜测运行版本：必须核对 Supervisor
# 当前进程的 /proc/PID/exe。任何无法验证的情况都保守地执行滚动重启。
running_matches_package() {
    local process=$1 binary=$2 pid expected_hash running_hash
    [[ -r "$stage/unpacked/bin/$binary" ]] || return 1
    pid=$(supervisor_running_pid "$process") || return 1
    [[ -r "/proc/$pid/exe" ]] || return 1
    expected_hash=$(sha256sum -- "$stage/unpacked/bin/$binary") || return 1
    running_hash=$(sha256sum -- "/proc/$pid/exe" 2>/dev/null) || return 1
    [[ "${expected_hash%% *}" == "${running_hash%% *}" ]] || return 1
    [[ "$(supervisor_running_pid "$process" || true)" == "$pid" ]]
}
restart_instance() {
    local index=$1 supervisor_process display_name port host ready stable attempt
    supervisor_process=${programs[$index]}
    display_name=${supervisor_process#*:}
    port=${ports[$index]}
    host=${hosts[$index]}
    printf 'Restarting %s...\n' "$display_name"
    if ! supervisorctl restart "$supervisor_process"; then
        printf 'Supervisor restart failed: %s; instance remains drained\n' "$supervisor_process" >&2
        return 1
    fi
    ready=0
    stable=0
    for attempt in {1..60}; do
        if supervisor_is_running "$supervisor_process" &&
           curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://$host:$port/health/ready"; then
            stable=$((stable + 1))
            if [[ $stable -ge 3 ]]; then
                ready=1
                break
            fi
        else
            stable=0
        fi
        sleep 2
    done
    if [[ $ready -ne 1 ]]; then
        printf 'Health check failed: %s on port %s; instance remains drained and rollout stopped\n' "$display_name" "$port" >&2
        return 1
    fi
    printf 'Healthy: %s (port %s)\n' "$display_name" "$port"
}
needs_restart() {
    local index=$1 supervisor_process display_name binary port host
    supervisor_process=${programs[$index]}
    display_name=${supervisor_process#*:}
    binary=${binaries[$index]}
    port=${ports[$index]}
    host=${hosts[$index]}
    if running_matches_package "$supervisor_process" "$binary" &&
       curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://$host:$port/health/ready"; then
        printf 'Unchanged running instance: %s (port %s); no restart needed\n' "$display_name" "$port"
        return 1
    fi
    return 0
}
rollout_one() {
    local index=$1 supervisor_process display_name port group drain
    supervisor_process=${programs[$index]}
    display_name=${supervisor_process#*:}
    port=${ports[$index]}
    group=${groups[$index]}
    drain=${drains[$index]}
    if ! needs_restart "$index"; then return 0; fi
    if [[ "$drain" -eq 1 && "$group" != none ]]; then
        printf 'Draining %s from Nginx...\n' "$display_name"
        run_nginx_control drain "$group" "$port"
    fi
    restart_instance "$index" || exit 1
    if [[ "$drain" -eq 1 && "$group" != none ]]; then
        run_nginx_control enable "$group" "$port"
        printf 'Restored %s to Nginx traffic\n' "$display_name"
    fi
}
run_batch_control() {
    local action=$1
    shift
    if ! MIDDLE_PLATFORM_ROOT="$root" bash "$nginx_control" batch "$action" "$@"; then
        printf 'Nginx batch %s failed; rollout stopped; inspect runtime upstream state\n' "$action" >&2
        exit 1
    fi
}
if [[ -n "${programs[0]:-}" ]]; then
    if [[ "$batch_capable" -eq 1 && "$service" == all ]]; then
        # One peer per upstream per round, with a single drain/reload and restore/reload.
        pending=()
        direct_indices=()
        for index in "${!programs[@]}"; do
            if [[ "${drains[$index]}" -ne 1 || "${groups[$index]}" == none ]]; then
                direct_indices+=("$index")
            else
                pending+=("$index")
            fi
        done
        round=0
        while [[ -n "${pending[0]:-}" ]]; do
            unset selected_groups
            declare -A selected_groups=()
            round_indices=() next_pending=() peers=() jobs=() healthy_peers=()
            for index in "${pending[@]}"; do
                group=${groups[$index]}
                if [[ -n "${selected_groups[$group]:-}" ]]; then
                    next_pending+=("$index")
                elif needs_restart "$index"; then
                    selected_groups[$group]=1
                    round_indices+=("$index")
                    peers+=("$group:${ports[$index]}")
                fi
            done
            pending=()
            if [[ -n "${next_pending[0]:-}" ]]; then pending=("${next_pending[@]}"); fi
            [[ -n "${round_indices[0]:-}" ]] || continue
            round=$((round + 1))
            printf 'Rolling batch %s: %s\n' "$round" "${peers[*]}"
            run_batch_control drain "${peers[@]}"
            for index in "${round_indices[@]}"; do
                restart_instance "$index" &
                jobs+=("$!")
            done
            failed=0
            for offset in "${!jobs[@]}"; do
                index=${round_indices[$offset]}
                if wait "${jobs[$offset]}"; then
                    healthy_peers+=("${groups[$index]}:${ports[$index]}")
                else
                    failed=1
                fi
            done
            # Restore successful peers even if another group failed, then abort.
            if [[ -n "${healthy_peers[0]:-}" ]]; then
                run_batch_control enable "${healthy_peers[@]}"
            fi
            if [[ "$failed" -ne 0 ]]; then
                printf 'Rolling batch failed; unhealthy instances remain drained; no later batch will run\n' >&2
                exit 1
            fi
            printf 'Completed rolling batch %s\n' "$round"
        done
        if [[ -n "${direct_indices[0]:-}" ]]; then
            for index in "${direct_indices[@]}"; do rollout_one "$index"; done
        fi
    else
        for index in "${!programs[@]}"; do rollout_one "$index"; done
    fi
fi
printf 'Rollout duration: %ss\n' "$((SECONDS - rollout_started))"
mv -fT -- "$archive" "$root/packages/$name"
rm -rf -- "$stage"
printf 'Upload and extraction complete. SQL was NOT executed.\n'
if [[ "$restart" == 0 || "$is_frontend_only" == 1 ]]; then
    printf 'No services were restarted.\n'
else
    printf 'Selected Supervisor programs were checked; changed or unverifiable instances were restarted.\n'
fi
printf 'Remote publish duration: %ss\n' "$((SECONDS - publish_started))"
