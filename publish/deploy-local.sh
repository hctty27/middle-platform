#!/usr/bin/env bash
# Deploy an already-uploaded release archive through the existing remote publisher.
set -euo pipefail

usage() {
    cat <<'USAGE'
Usage: deploy-local.sh <absolute-archive-path> [--service all|config-center|config-center-access|sdk-core|sdk-service|sdk-event-worker|sdk-admin|admin] [--skip-restart] [--root /data/middle-platform]

The archive must match the selected service (use package.ps1 -Service for partial releases).
Requires publish-remote.sh in the same directory. SQL is never executed.
USAGE
}
die() { printf 'Local deploy: %s\n' "$*" >&2; exit 2; }

root=${MIDDLE_PLATFORM_ROOT:-/data/middle-platform}
service=all
restart=1
archive=''
while [[ $# -gt 0 ]]; do
    case "$1" in
        --service|--root)
            [[ $# -ge 2 && -n "$2" ]] || die "Missing value for $1"
            if [[ "$1" == --service ]]; then service=$2; else root=$2; fi
            shift 2
            ;;
        --skip-restart) restart=0; shift ;;
        -h|--help) usage; exit 0 ;;
        --*) die "Unsupported option: $1" ;;
        *)
            [[ -z "$archive" ]] || die 'Only one archive may be specified'
            archive=$1
            shift
            ;;
    esac
done
[[ -n "$archive" ]] || { usage >&2; exit 2; }
case "$service" in
    all|config-center|config-center-access|sdk-core|sdk-service|sdk-event-worker|sdk-admin|admin) ;;
    *) die "Unsupported service: $service" ;;
esac
[[ "$service" != admin ]] || restart=0
root=${root%/}
if [[ ! "$root" =~ ^/[A-Za-z0-9_/-]+$ || "$root" == / || "/$root/" == *'/../'* || "/$root/" == *'/./'* ]]; then
    die 'Root must be an absolute non-root directory without dot segments'
fi
[[ -d "$root" && ! -L "$root" ]] || die "Missing or symlinked deployment root: $root"
[[ "$archive" == /* && -f "$archive" && ! -L "$archive" ]] || die 'Archive must be an existing non-symlink regular file with an absolute path'
name=$(basename -- "$archive")
[[ "$name" =~ ^middle-platform-[A-Za-z0-9][A-Za-z0-9._-]*-linux-(amd64|arm64)\.tar\.gz$ ]] || die "Invalid archive name: $name"

script_dir=$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd -P)
remote="$script_dir/publish-remote.sh"
[[ -f "$remote" && ! -L "$remote" ]] || die "Missing or symlinked publish-remote.sh in $script_dir"
bash -n "$remote" || die 'Invalid publish-remote.sh syntax'
for command in od tr sha256sum cp mkdir rm; do
    command -v "$command" >/dev/null || die "Required command not found: $command"
done

# publish-remote.sh requires a private .publish-<32 hex chars> directory.
# Copy first, then hash the staged bytes to avoid relying on a mutable upload.
umask 077
nonce=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
[[ "$nonce" =~ ^[a-f0-9]{32}$ ]] || die 'Could not generate a secure staging name'
stage="$root/.publish-$nonce"
mkdir -- "$stage" || die "Could not create private staging directory: $stage"
trap 'rm -rf -- "$stage"' EXIT
cp -- "$archive" "$stage/$name"
digest=$(sha256sum -- "$stage/$name")
digest=${digest%% *}
printf 'Deploying uploaded archive: %s (service=%s restart=%s)\n' "$name" "$service" "$restart"
bash "$remote" "$root" "$stage/$name" "$digest" "$restart" "$service" auto
