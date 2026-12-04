#!/usr/bin/env bash
set -euo pipefail
publish_started=$SECONDS

if [[ $# -ne 3 && $# -ne 5 && $# -ne 6 ]]; then
    printf 'Usage: publish-remote.sh <target-directory> <archive> <sha256> [restart-flag service name:port,...]\n' >&2
    exit 2
fi
root=$1
archive=$2
expected=$3
restart=${4:-0}
service=${5:-all}
plan=${6:--}
case "$service" in
    all|config-center|config-center-access|sdk-core|sdk-service|sdk-event-worker|sdk-admin|admin) ;;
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
for command in sha256sum tar find mktemp cp mv chmod mkdir uname flock cmp stat; do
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

tar -tzf "$archive" > "$stage/entries"
while IFS= read -r entry; do
    case "$entry" in
        bin/|bin/*|admin/|admin/*|sql/|sql/*) ;;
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
has_binary=0
for binary in config-center config-center-access sdk-core sdk-service sdk-event-worker sdk-admin; do
    if [[ -e "$stage/unpacked/bin/$binary" ]]; then
        if [[ ! -f "$stage/unpacked/bin/$binary" || ! -x "$stage/unpacked/bin/$binary" ]]; then
            printf 'Missing or non-executable binary: %s\n' "$binary" >&2
            exit 1
        fi
        has_binary=1
    fi
    if [[ "$service" == all && "$binary" != config-center-access && "$binary" != sdk-event-worker && ! -x "$stage/unpacked/bin/$binary" ]]; then
        printf 'Full package is missing binary: %s\n' "$binary" >&2
        exit 1
    fi
    if [[ "$service" != all && "$service" != "$binary" && -e "$stage/unpacked/bin/$binary" ]]; then
        printf 'Unexpected binary for selected service: %s\n' "$binary" >&2
        exit 1
    fi
done
if [[ "$service" != all && "$service" != admin && ! -x "$stage/unpacked/bin/$service" ]]; then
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
if [[ -d "$stage/unpacked/admin" && ! -f "$stage/unpacked/admin/index.html" ]]; then
    printf 'Missing admin/index.html\n' >&2
    exit 1
fi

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
    ensure_directory "$(dirname -- "$relative")"
done < "$stage/files"

# 替换应用文件前，验证所有待重启的 Supervisor 实例。
# 重启计划只包含 Supervisor 进程名和本地健康检查端口，不含密钥。
programs=()
ports=()
groups=()
batch_capable=0
batch_peers=()
if [[ "$restart" == 1 && "$service" != admin ]]; then
    for command in supervisorctl curl grep sleep; do
        command -v "$command" >/dev/null || { printf 'Required command not found: %s\n' "$command" >&2; exit 1; }
    done
    # Server-local deployment supplies 'auto'; Windows publishing keeps its explicit plan.
    # Keep this topology aligned with publish.ps1 and the Supervisor configs.
    if [[ "$plan" == auto ]]; then
        case "$service" in
            all)
                plan='config-center-1:8201,config-center-2:8202,sdk-core-1:8211,sdk-core-2:8212,sdk-service-1:8221,sdk-service-2:8222,sdk-service-3:8223,sdk-service-4:8224,sdk-admin-1:8231'
                ;;
            config-center) plan='config-center-1:8201,config-center-2:8202' ;;
            config-center-access) plan='config-center-access:8291' ;;
            sdk-core) plan='sdk-core-1:8211,sdk-core-2:8212' ;;
            sdk-service) plan='sdk-service-1:8221,sdk-service-2:8222,sdk-service-3:8223,sdk-service-4:8224' ;;
            sdk-event-worker) plan='sdk-event-worker:8232' ;;
            sdk-admin) plan='sdk-admin-1:8231' ;;
        esac
    fi
    if [[ -z "$plan" || "$plan" == "-" || ${#plan} -gt 4096 ]]; then
        printf 'Missing or oversized Supervisor restart plan; no application files were changed\n' >&2
        exit 1
    fi
    declare -A seen=()
    IFS=',' read -r -a requested <<< "$plan"
    for entry in "${requested[@]}"; do
        if [[ ! "$entry" =~ ^(config-center-access|config-center|sdk-core|sdk-service|sdk-event-worker|sdk-admin)(-[1-9][0-9]*)?:([0-9]{1,5})$ ]]; then
            printf 'Invalid Supervisor plan entry: %s\n' "$entry" >&2
            exit 1
        fi
        module="${BASH_REMATCH[1]}"
        program="${module}${BASH_REMATCH[2]:-}"
        port="${BASH_REMATCH[3]}"
        if [[ ( "$service" != all && "$module" != "$service" ) || ( "$service" == all && ( "$module" == config-center-access || "$module" == sdk-event-worker ) ) ]]; then
            printf 'Supervisor plan entry outside selected service: %s\n' "$program" >&2
            exit 1
        fi
        case "$program:$port" in
            config-center-1:8201|config-center-2:8202) group=config-center ;;
            sdk-core-1:8211|sdk-core-2:8212) group=sdk-core ;;
            sdk-service-1:8221|sdk-service-2:8222|sdk-service-3:8223|sdk-service-4:8224) group=sdk-service ;;
            config-center-access:8291|sdk-event-worker:8232) group=none ;;
            sdk-admin-1:8231) group=sdk-admin ;;
            *) printf 'Supervisor process and health port do not match: %s:%s\n' "$program" "$port" >&2; exit 1 ;;
        esac
        if [[ -n "${seen[$program]:-}" ]]; then
            printf 'Duplicate Supervisor process in plan: %s\n' "$program" >&2
            exit 1
        fi
        seen["$program"]=1
        programs+=("$program")
        ports+=("$((10#$port))")
        groups+=("$group")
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
        sdk-event-worker) required=(sdk-event-worker) ;;
        sdk-admin) required=(sdk-admin-1) ;;
        config-center-access) required=(config-center-access) ;;
    esac
    for required_program in "${required[@]}"; do
        if [[ -z "${seen[$required_program]:-}" ]]; then
            printf 'Incomplete Supervisor restart plan; missing %s\n' "$required_program" >&2
            exit 1
        fi
    done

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
    # 运维脚本独立维护，仅在有 Nginx upstream 的实例需要重启时检查。
    for group in "${groups[@]}"; do
        if [[ "$group" != none ]]; then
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
            break
        fi
    done
    # First check all selected instances before changing any upstream membership.
    recovery_indices=()
    for index in "${!programs[@]}"; do
        program="${programs[$index]}"
        group="${groups[$index]}"
        port="${ports[$index]}"
        supervisor_process="$program"
        if [[ "$group" != none ]]; then supervisor_process="$group:$program"; fi
        if ! supervisorctl status "$supervisor_process" | grep -Eq "^$supervisor_process[[:space:]]+RUNNING([[:space:]]|$)"; then
            printf 'Supervisor program is unavailable or not RUNNING: %s; no application files were changed\n' "$supervisor_process" >&2
            exit 1
        fi
        if ! curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://127.0.0.1:$port/health/ready"; then
            printf 'Instance is not Ready: %s on port %s; no application files were changed\n' "$program" "$port" >&2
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
                    printf 'Found drained instance: %s (port %s); health verification required before recovery\n' "$program" "$port"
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
            [[ "$group" != none ]] || continue
            if grep -Fxq "UPSTREAM_DOWN $group $port" <<< "$validation_output"; then
                recovery_indices+=("$index")
                down_count=$((down_count + 1))
                printf 'Found drained instance: %s (port %s); health verification required before recovery\n' "${programs[$index]}" "$port"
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
    # Bash 4.2/4.3 with nounset rejects expansion of an empty array.
    if [[ -n "${recovery_indices[0]:-}" ]]; then
        for index in "${recovery_indices[@]}"; do
            program="${programs[$index]}"
            group="${groups[$index]}"
            port="${ports[$index]}"
            supervisor_process="$group:$program"
            for attempt in 1 2 3; do
                if ! supervisorctl status "$supervisor_process" | grep -Eq "^$supervisor_process[[:space:]]+RUNNING([[:space:]]|$)" ||
                   ! http_status=$(curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 -w '%{http_code}' "http://127.0.0.1:$port/health/ready") ||
                   [[ "$http_status" != 200 ]]; then
                    printf 'Cannot recover %s on port %s: health check %s/3 failed; instance remains down; no application files were changed\n' "$program" "$port" "$attempt" >&2
                    exit 1
                fi
                if [[ "$attempt" -lt 3 ]]; then sleep 2; fi
            done
            run_nginx_control recover "$group" "$port"
            run_nginx_control validate "$group" "$port"
            printf 'Recovered %s to Nginx traffic before rollout (port %s)\n' "$program" "$port"
        done
    fi
fi

printf 'Preflight duration: %ss\n' "$((SECONDS - publish_started))"
install_started=$SECONDS
temporary=''
trap 'if [[ -n "$temporary" ]]; then rm -f -- "$temporary"; fi' EXIT
while IFS= read -r -d '' source; do
    relative=${source#"$stage/unpacked/"}
    target="$root/$relative"
    if [[ "$relative" == admin/config.js && ( -e "$target" || -L "$target" ) ]]; then
        printf 'Preserved admin/config.js\n'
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
    local process=$1 binary=$2 status pid expected_hash running_hash
    [[ -r "$stage/unpacked/bin/$binary" ]] || return 1
    status=$(supervisorctl status "$process") || return 1
    [[ "$status" =~ ^"$process"[[:space:]]+RUNNING[[:space:]]+pid[[:space:]]+([1-9][0-9]*)(,|[[:space:]]|$) ]] || return 1
    pid=${BASH_REMATCH[1]}
    [[ -r "/proc/$pid/exe" ]] || return 1
    expected_hash=$(sha256sum -- "$stage/unpacked/bin/$binary") || return 1
    running_hash=$(sha256sum -- "/proc/$pid/exe" 2>/dev/null) || return 1
    [[ "${expected_hash%% *}" == "${running_hash%% *}" ]] || return 1
    status=$(supervisorctl status "$process") || return 1
    [[ "$status" =~ ^"$process"[[:space:]]+RUNNING[[:space:]]+pid[[:space:]]+([1-9][0-9]*)(,|[[:space:]]|$) ]] || return 1
    [[ "${BASH_REMATCH[1]}" == "$pid" ]]
}
restart_instance() {
    local index=$1 program port group supervisor_process ready stable attempt
    program=${programs[$index]}
    port=${ports[$index]}
    group=${groups[$index]}
    supervisor_process="$program"
    if [[ "$group" != none ]]; then supervisor_process="$group:$program"; fi
    printf 'Restarting %s...\n' "$program"
    if ! supervisorctl restart "$supervisor_process"; then
        printf 'Supervisor restart failed: %s; instance remains drained\n' "$supervisor_process" >&2
        return 1
    fi
    ready=0
    stable=0
    for attempt in {1..60}; do
        if supervisorctl status "$supervisor_process" | grep -Eq '[[:space:]]RUNNING[[:space:]]' &&
           curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://127.0.0.1:$port/health/ready"; then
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
        printf 'Health check failed: %s on port %s; instance remains drained and rollout stopped\n' "$program" "$port" >&2
        return 1
    fi
    printf 'Healthy: %s (port %s)\n' "$program" "$port"
}
needs_restart() {
    local index=$1 program port group supervisor_process binary
    program=${programs[$index]}
    port=${ports[$index]}
    group=${groups[$index]}
    supervisor_process="$program"
    binary="$program"
    if [[ "$group" != none ]]; then supervisor_process="$group:$program"; binary="$group"; fi
    if running_matches_package "$supervisor_process" "$binary" &&
       curl -fsS -o /dev/null --connect-timeout 2 --max-time 3 "http://127.0.0.1:$port/health/ready"; then
        printf 'Unchanged running instance: %s (port %s); no restart needed\n' "$program" "$port"
        return 1
    fi
    return 0
}
rollout_one() {
    local index=$1 program port group
    program=${programs[$index]}
    port=${ports[$index]}
    group=${groups[$index]}
    if ! needs_restart "$index"; then return 0; fi
    # sdk-admin currently has only one peer: do not drain the sole upstream.
    # Its restart has a brief management-only outage; other service groups remain online.
    if [[ "$group" != none && "$group" != sdk-admin ]]; then
        printf 'Draining %s from Nginx...\n' "$program"
        run_nginx_control drain "$group" "$port"
    fi
    restart_instance "$index" || exit 1
    if [[ "$group" != none && "$group" != sdk-admin ]]; then
        run_nginx_control enable "$group" "$port"
        printf 'Restored %s to Nginx traffic\n' "$program"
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
        # No parallel mutations of Nginx files; only Supervisor and Ready checks run concurrently.
        pending=()
        access_indices=()
        for index in "${!programs[@]}"; do
            if [[ "${groups[$index]}" == none || "${groups[$index]}" == sdk-admin ]]; then
                access_indices+=("$index")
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
        if [[ -n "${access_indices[0]:-}" ]]; then
            for index in "${access_indices[@]}"; do rollout_one "$index"; done
        fi
    else
        for index in "${!programs[@]}"; do rollout_one "$index"; done
    fi
fi
printf 'Rollout duration: %ss\n' "$((SECONDS - rollout_started))"
mv -fT -- "$archive" "$root/packages/$name"
rm -rf -- "$stage"
printf 'Upload and extraction complete. SQL was NOT executed.\n'
if [[ "$restart" == 0 || "$service" == admin ]]; then
    printf 'No services were restarted.\n'
else
    printf 'Selected Supervisor programs were checked; changed or unverifiable instances were restarted.\n'
fi
printf 'Remote publish duration: %ss\n' "$((SECONDS - publish_started))"
