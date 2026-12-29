# 将 Go 服务和 Vue 前端交叉编译、校验，并打包为 Linux 发布归档。
# Windows / Linux 统一生成 tar.gz，显式设置 bin/ 下 Linux ELF 的 0755 执行权限。
# 用法：.\publish\package.ps1 [-Version v1] [-Service all|config-center|sdk-core|sdk-service|sdk-admin|analytics-service|admin|analytics-web] [-SkipFrontend] [-Fast]
# 默认 -Service all 会打包全部 6 个后端二进制（含 analytics-service/analytics-backfill）和两个前端（admin/、analytics-web/）。
# 依赖：Go；启用前端构建时还需要 npm。真实凭据和生产 YAML 不打包。
[CmdletBinding()]
param(
    [ValidateSet('amd64', 'arm64')]
    [string]$Arch = 'amd64',

    [string]$Version = '',

    [switch]$SkipFrontend,

    [switch]$IncludeAdmin,

    [ValidateSet('all', 'config-center', 'sdk-core', 'sdk-service', 'sdk-admin', 'analytics-service', 'admin', 'analytics-web')]
    [string]$Service = 'all',

    [switch]$Fast
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (($Service -eq 'admin' -or $Service -eq 'analytics-web') -and $SkipFrontend) {
    throw "只打包 $Service 时不能指定 -SkipFrontend"
}
if ($IncludeAdmin -and $Service -ne 'all') {
    throw '-IncludeAdmin 只能与默认的 -Service all 一起使用。'
}
if ($IncludeAdmin -and $SkipFrontend) {
    throw '-IncludeAdmin 与 -SkipFrontend 不能同时使用。'
}
$buildAdmin = -not $SkipFrontend -and ($Service -eq 'admin' -or $Service -eq 'all')
$buildAnalyticsWeb = -not $SkipFrontend -and ($Service -eq 'analytics-web' -or $Service -eq 'all')
$buildFrontend = $buildAdmin -or $buildAnalyticsWeb
$buildTimer = [System.Diagnostics.Stopwatch]::StartNew()

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$outputRoot = Join-Path $repoRoot 'dist'
$gitCommit = 'unknown'

# 内容指纹同时包含相对路径，包含未提交/本地 .env 文件但不输出其内容。
function Get-TextFingerprint {
    param([string]$Text)
    $sha = [System.Security.Cryptography.SHA256]::Create()
    try {
        return ([System.BitConverter]::ToString($sha.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($Text)))).Replace('-', '')
    } finally {
        $sha.Dispose()
    }
}
function Get-TreeFingerprint {
    param([string]$Directory, [string[]]$Exclude = @())
    $items = @(Get-ChildItem -LiteralPath $Directory -Force | Where-Object { $_.Name -notin $Exclude })
    $entries = foreach ($item in $items) {
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw "Cannot fingerprint linked frontend path: $($item.Name)"
        }
        $item
        if ($item.PSIsContainer) { Get-ChildItem -LiteralPath $item.FullName -Recurse -Force }
    }
    $lines = foreach ($item in @($entries | Sort-Object FullName)) {
        if (($item.Attributes -band [System.IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw "Cannot fingerprint linked frontend path: $($item.Name)"
        }
        if (-not $item.PSIsContainer) {
            $relative = $item.FullName.Substring($Directory.Length + 1).Replace('\', '/')
            $pathKey = [Convert]::ToBase64String([System.Text.Encoding]::UTF8.GetBytes($relative))
            "$pathKey $((Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash)"
        }
    }
    return Get-TextFingerprint ($lines -join [char]10)
}

# 校验本地构建工具是否存在，缺失时直接失败，避免生成不完整发布包。
function Require-Command {
    param([string]$Name)
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "未找到必需的命令: $Name"
    }
}

# PowerShell 必须显式检查外部进程退出码，确保 Go/npm 失败会终止打包。
function Assert-ExitCode {
    param([string]$Operation)
    if ($LASTEXITCODE -ne 0) {
        throw "$Operation 执行失败，退出码: $LASTEXITCODE"
    }
}

function Test-RequiredFrontendFiles {
    param([string]$DistDir, [string[]]$RequiredFiles)
    foreach ($relativeFile in $RequiredFiles) {
        if (-not (Test-Path -LiteralPath (Join-Path $DistDir $relativeFile) -PathType Leaf)) {
            return $false
        }
    }
    return $true
}

function Build-FrontendApp {
    param(
        [string]$Label,
        [string]$FrontendDir,
        [string]$TargetDir,
        [string[]]$RequiredFiles,
        [string]$NpmCommand,
        [string[]]$GoHost,
        [string]$ScriptPath,
        [switch]$UseFast
    )
    $frontendTimer = [System.Diagnostics.Stopwatch]::StartNew()
    Write-Host "正在构建 $Label..."
    Push-Location $FrontendDir
    try {
        $lockFile = Join-Path $FrontendDir 'package-lock.json'
        $marker = Join-Path $FrontendDir 'node_modules/.middle-platform-lock.sha256'
        $buildMarker = Join-Path $FrontendDir 'node_modules/.middle-platform-build.sha256'
        $distDir = Join-Path $FrontendDir 'dist'
        $nodeVersion = (& node --version | Out-String).Trim()
        Assert-ExitCode 'node --version'
        $npmVersion = (& $NpmCommand --version | Out-String).Trim()
        Assert-ExitCode 'npm --version'
        $buildEnvironment = @(Get-ChildItem Env: | Where-Object {
            $_.Name -match '^(VITE_|NODE_ENV$|NODE_OPTIONS$|CI$|NPM_CONFIG_)'
        } | Sort-Object Name | ForEach-Object {
            Get-TextFingerprint ($_.Name + '=' + $_.Value)
        })
        $toolchainKey = Get-TextFingerprint (@($nodeVersion, $npmVersion, $GoHost[0], $GoHost[1]) + $buildEnvironment -join [char]10)
        $dependencyKey = Get-TextFingerprint (@(
            (Get-FileHash -LiteralPath $lockFile -Algorithm SHA256).Hash
            (Get-FileHash -LiteralPath (Join-Path $FrontendDir 'package.json') -Algorithm SHA256).Hash
            $toolchainKey
            $(if (Test-Path -LiteralPath (Join-Path $FrontendDir '.npmrc') -PathType Leaf) {
                (Get-FileHash -LiteralPath (Join-Path $FrontendDir '.npmrc') -Algorithm SHA256).Hash
            } else { 'no-npmrc' })
        ) -join [char]10)
        $sourceKey = $null
        $reuseBuild = $false
        try {
            $sourceKey = Get-TextFingerprint (@(
                $toolchainKey
                (Get-FileHash -LiteralPath $ScriptPath -Algorithm SHA256).Hash
                (Get-TreeFingerprint $FrontendDir @('node_modules', 'dist', '.git'))
            ) -join [char]10)
            if ((Test-Path -LiteralPath $buildMarker -PathType Leaf) -and (Test-RequiredFrontendFiles $distDir $RequiredFiles)) {
                $cached = [System.IO.File]::ReadAllText($buildMarker).Trim()
                $reuseBuild = ($cached -eq ($sourceKey + ':' + (Get-TreeFingerprint $distDir)))
            }
        } catch {
            $sourceKey = $null
            Write-Host "无法验证 $Label 构建缓存，执行完整构建。"
        }
        if ($reuseBuild) {
            Write-Host "$Label 源码、构建环境及产物未变化，跳过 npm ci 和构建。"
        } else {
            Remove-Item -LiteralPath $buildMarker -Force -ErrorAction SilentlyContinue
            $reuseModules = $UseFast -and (Test-Path -LiteralPath $marker -PathType Leaf) -and
                (Test-Path -LiteralPath (Join-Path $FrontendDir 'node_modules/.package-lock.json') -PathType Leaf) -and
                ([System.IO.File]::ReadAllText($marker).Trim() -eq $dependencyKey)
            if (-not $reuseModules) {
                & $NpmCommand ci --no-audit --no-fund
                Assert-ExitCode "npm ci ($Label)"
                [System.IO.File]::WriteAllText($marker, $dependencyKey, (New-Object System.Text.UTF8Encoding($false)))
            } else {
                Write-Host "依赖指纹未变化，快速模式复用 $Label node_modules。"
            }
            # 不允许构建失败或旧 dist 残留被误认为本次成功产物。
            if (Test-Path -LiteralPath $distDir) { Remove-Item -LiteralPath $distDir -Recurse -Force }
            & $NpmCommand run build
            Assert-ExitCode "npm run build ($Label)"
            if ($sourceKey -and (Test-RequiredFrontendFiles $distDir $RequiredFiles)) {
                try {
                    $currentSourceKey = Get-TextFingerprint (@(
                        $toolchainKey
                        (Get-FileHash -LiteralPath $ScriptPath -Algorithm SHA256).Hash
                        (Get-TreeFingerprint $FrontendDir @('node_modules', 'dist', '.git'))
                    ) -join [char]10)
                    if ($currentSourceKey -eq $sourceKey) {
                        $cacheValue = $sourceKey + ':' + (Get-TreeFingerprint $distDir)
                        [System.IO.File]::WriteAllText($buildMarker, $cacheValue, (New-Object System.Text.UTF8Encoding($false)))
                    }
                } catch {
                    Write-Host "$Label 构建成功，但未保存构建缓存。"
                }
            }
        }
    }
    finally {
        Pop-Location
    }

    $distDir = Join-Path $FrontendDir 'dist'
    foreach ($relativeFile in $RequiredFiles) {
        if (-not (Test-Path -LiteralPath (Join-Path $distDir $relativeFile) -PathType Leaf)) {
            throw "$Label 构建未生成 dist/$relativeFile"
        }
    }
    New-Item -ItemType Directory -Force -Path $TargetDir | Out-Null
    Copy-Item -Path (Join-Path $distDir '*') -Destination $TargetDir -Recurse -Force
    Write-Host ("$Label 构建耗时: {0:N1}s" -f $frontendTimer.Elapsed.TotalSeconds)
}

Require-Command 'go'
$goHost = @(& go env GOHOSTOS GOHOSTARCH)
Assert-ExitCode 'go env GOHOSTOS GOHOSTARCH'
if ($goHost.Count -ne 2) {
    throw '无法识别当前 Go 主机平台'
}
if ($buildFrontend) {
    $npmCommand = if ($env:OS -eq 'Windows_NT') { 'npm.cmd' } else { 'npm' }
    Require-Command $npmCommand
    Require-Command 'node'
}

# Git 提交信息仅用于版本追踪；工作树不可读取时仍允许构建。
if (Get-Command 'git' -ErrorAction SilentlyContinue) {
    try {
        $gitOutput = @(& git -C $repoRoot rev-parse --verify HEAD 2>$null)
        if ($LASTEXITCODE -eq 0 -and $gitOutput.Count -gt 0) {
            $candidate = ([string]$gitOutput[0]).Trim()
            if ($candidate -match '^[0-9a-fA-F]{40}$') {
                $gitCommit = $candidate
            }
        }
    }
    catch {
        $gitCommit = 'unknown'
    }
}
if ([string]::IsNullOrWhiteSpace($Version)) {
    $stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
    if ($gitCommit -ne 'unknown') {
        $Version = 'git-' + $gitCommit.Substring(0, 12) + '-' + $stamp
    } else {
        $Version = 'local-' + $stamp
    }
}

if ($Version -notmatch '^[A-Za-z0-9][A-Za-z0-9._-]{0,79}$') {
    throw "发布版本号不合法: $Version"
}

$releaseName = "middle-platform-$Version-linux-$Arch"
# 临时构建目录不放进 dist，避免留下解压目录或中间文件。
$stageDir = Join-Path ([System.IO.Path]::GetTempPath()) ("middle-platform-" + [guid]::NewGuid().ToString('N'))
$binDir = Join-Path $stageDir 'bin'
$archivePath = Join-Path $outputRoot "$releaseName.tar.gz"

New-Item -ItemType Directory -Force -Path $outputRoot | Out-Null
New-Item -ItemType Directory -Force -Path $binDir | Out-Null

# 保存调用者的 Go 环境变量；结束时恢复，避免跨平台编译设置残留。
$originalGoOS = [Environment]::GetEnvironmentVariable('GOOS', 'Process')
$originalGoArch = [Environment]::GetEnvironmentVariable('GOARCH', 'Process')
$originalCgo = [Environment]::GetEnvironmentVariable('CGO_ENABLED', 'Process')
$originalGoWork = [Environment]::GetEnvironmentVariable('GOWORK', 'Process')
$originalConsoleOutputEncoding = [Console]::OutputEncoding
$originalOutputEncoding = $OutputEncoding

try {
    # Windows PowerShell 5.1 默认按系统代码页解码原生程序输出；Go/npm 统一使用 UTF-8。
    if ($env:OS -eq 'Windows_NT') {
        $utf8 = New-Object System.Text.UTF8Encoding($false)
        [Console]::OutputEncoding = $utf8
        $OutputEncoding = $utf8
    }
    $env:GOOS = 'linux'
    $env:GOARCH = $Arch
    $env:CGO_ENABLED = '0'
    $env:GOWORK = 'off'

    # 统一 Go 服务构建清单（含运营分析服务与历史回填工具）；数据库由人工执行 SQL。
    $targets = @(
        @{ Module = 'config-center';        Command = 'config-center';        Output = 'config-center' },
        @{ Module = 'sdk-core';             Command = 'sdk-core';             Output = 'sdk-core' },
        @{ Module = 'sdk-service';          Command = 'sdk-service';          Output = 'sdk-service' },
        @{ Module = 'sdk-admin';            Command = 'sdk-admin';            Output = 'sdk-admin' },
        @{ Module = 'analytics-service';    Command = 'analytics-service';    Output = 'analytics-service' },
        @{ Module = 'analytics-service';    Command = 'analytics-backfill';   Output = 'analytics-backfill' }
    )

    if ($Service -eq 'admin' -or $Service -eq 'analytics-web') {
        $targets = @()
    } elseif ($Service -eq 'analytics-service') {
        $targets = @($targets | Where-Object { $_.Module -eq 'analytics-service' })
    } elseif ($Service -ne 'all') {
        $targets = @($targets | Where-Object { $_.Output -eq $Service })
    }

    foreach ($target in $targets) {
        $targetTimer = [System.Diagnostics.Stopwatch]::StartNew()
        Write-Host "正在为 linux/$Arch 构建 $($target.Output)..."
        $moduleDir = Join-Path $repoRoot $target.Module
        $outputFile = Join-Path $binDir $target.Output
        Push-Location $moduleDir
        try {
            # 关闭自动 VCS stamping，避免本机 Git 元数据错误导致构建 exit status 128。
            & go build -mod=readonly -buildvcs=false -trimpath '-ldflags=-s -w' -o $outputFile "./cmd/$($target.Command)"
            Assert-ExitCode "go build $($target.Output)"
        }
        finally {
            Pop-Location
        }
        if (-not (Test-Path -LiteralPath $outputFile -PathType Leaf)) {
            throw "缺少编译产物: $outputFile"
        }
        Write-Host ("$($target.Output) 构建耗时: {0:N1}s" -f $targetTimer.Elapsed.TotalSeconds)
    }

    # 仅单服务包随附人工审阅用 SQL（绝不自动执行，也不含 archive/）；组合包(-Service all)按 CI 契约只含 bin/ 与前端。
    if ($Service -ne 'admin' -and $Service -ne 'analytics-web' -and $Service -ne 'all') {
        $sqlDir = Join-Path $stageDir 'sql'
        $centerTargetDir = Join-Path $sqlDir 'config_center'
        $centerMigrationsTarget = Join-Path $centerTargetDir 'migrations'
        $opsTargetDir = Join-Path $sqlDir 'ops_analytics'
        New-Item -ItemType Directory -Force -Path $centerMigrationsTarget, $opsTargetDir | Out-Null

        $centerSchema = Join-Path $repoRoot 'db/config_center/schema.sql'
        $opsSchema = Join-Path $repoRoot 'db/ops_analytics/schema.sql'
        foreach ($path in @($centerSchema, $opsSchema)) {
            if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
                throw "缺少全量 SQL: $path"
            }
        }
        Copy-Item -LiteralPath $centerSchema -Destination $centerTargetDir
        Copy-Item -LiteralPath $opsSchema -Destination $opsTargetDir

        $centerMigrations = @(Get-ChildItem -LiteralPath (Join-Path $repoRoot 'db/config_center/migrations') -File -Filter '*.sql' | Sort-Object Name)
        $expectedCenterVersion = 48
        foreach ($sqlFile in $centerMigrations) {
            $match = [regex]::Match($sqlFile.Name, '^V([0-9]{4})__[a-z0-9_]+\.sql$')
            if (-not $match.Success -or [int]$match.Groups[1].Value -ne $expectedCenterVersion) {
                throw "config_center 活跃增量 SQL 编号不合法或不连续: $($sqlFile.Name)，预期 V$($expectedCenterVersion.ToString('0000'))"
            }
            Copy-Item -LiteralPath $sqlFile.FullName -Destination $centerMigrationsTarget
            $expectedCenterVersion++
        }
        if ($centerMigrations.Count -eq 0) { throw '未找到 config_center 活跃增量 SQL' }

        if ($Service -eq 'analytics-service') {
            $opsMigrationsTarget = Join-Path $opsTargetDir 'migrations'
            New-Item -ItemType Directory -Force -Path $opsMigrationsTarget | Out-Null
            $opsMigrations = @(Get-ChildItem -LiteralPath (Join-Path $repoRoot 'db/ops_analytics/migrations') -File -Filter '*.sql' | Sort-Object Name)
            $expectedOpsVersion = 1
            foreach ($sqlFile in $opsMigrations) {
                $match = [regex]::Match($sqlFile.Name, '^V([0-9]{4})__[a-z0-9_]+\.sql$')
                if (-not $match.Success -or [int]$match.Groups[1].Value -ne $expectedOpsVersion) {
                    throw "运营分析增量 SQL 编号不合法或不连续: $($sqlFile.Name)，预期 V$($expectedOpsVersion.ToString('0000'))"
                }
                Copy-Item -LiteralPath $sqlFile.FullName -Destination $opsMigrationsTarget
                $expectedOpsVersion++
            }
            if ($opsMigrations.Count -eq 0) { throw '未找到运营分析增量 SQL' }
            $clickhouseDir = Join-Path $stageDir 'clickhouse'
            New-Item -ItemType Directory -Force -Path $clickhouseDir | Out-Null
            $chMigrationFiles = @(Get-ChildItem -LiteralPath (Join-Path $repoRoot 'db/clickhouse/migrations') -File -Filter '20261229_*.sql' | Sort-Object Name)
            if ($chMigrationFiles.Count -eq 0) { throw '缺少 ClickHouse 20261229_*.sql 迁移脚本' }
            $chMigrationFiles | Copy-Item -Destination $clickhouseDir
        }
    }

    if ($buildAdmin) {
        Build-FrontendApp -Label 'Vue 管理端 (admin)' -FrontendDir (Join-Path $repoRoot 'admin') -TargetDir (Join-Path $stageDir 'admin') -RequiredFiles @('index.html', 'docs/index.html', 'docs/guide.html') -NpmCommand $npmCommand -GoHost $goHost -ScriptPath $PSCommandPath -UseFast:$Fast
    }
    if ($buildAnalyticsWeb) {
        Build-FrontendApp -Label '运营分析前端 (analytics-web)' -FrontendDir (Join-Path $repoRoot 'analytics-web') -TargetDir (Join-Path $stageDir 'analytics-web') -RequiredFiles @('index.html') -NpmCommand $npmCommand -GoHost $goHost -ScriptPath $PSCommandPath -UseFast:$Fast
    }

    # 在本机运行 Go 打包辅助程序，避免 Windows 交叉编译环境阻止 go run。
    $env:GOOS = ([string]$goHost[0]).Trim()
    $env:GOARCH = ([string]$goHost[1]).Trim()
    $env:CGO_ENABLED = '0'

    $archiveTool = Join-Path $PSScriptRoot 'package-archive.go'
    $archiveToolToRun = $archiveTool
    $archiveBytes = [System.IO.File]::ReadAllBytes($archiveTool)

    # 兼容本地被 Windows PowerShell 重定向为 UTF-16 的 Go 源码；
    # 只使用临时 UTF-8 副本，不覆盖开发者的工作区文件。
    $isUtf16Le = $archiveBytes.Length -ge 2 -and $archiveBytes[0] -eq 0xFF -and $archiveBytes[1] -eq 0xFE
    $isUtf16Be = $archiveBytes.Length -ge 2 -and $archiveBytes[0] -eq 0xFE -and $archiveBytes[1] -eq 0xFF
    if ($isUtf16Le -or $isUtf16Be) {
        $sourceEncoding = if ($isUtf16Le) { [System.Text.Encoding]::Unicode } else { [System.Text.Encoding]::BigEndianUnicode }
        $sourceText = $sourceEncoding.GetString($archiveBytes, 2, $archiveBytes.Length - 2)
        $archiveToolToRun = Join-Path $stageDir 'package-archive.go'
        [System.IO.File]::WriteAllText($archiveToolToRun, $sourceText, (New-Object System.Text.UTF8Encoding($false)))
        Write-Warning '检测到 package-archive.go 是 UTF-16，已使用临时 UTF-8 副本执行。请检查本地源文件编码。'
    } elseif ([System.Array]::IndexOf($archiveBytes, [byte]0) -ge 0) {
        throw 'package-archive.go 包含 NUL 字节，无法作为 Go 源码执行。请检查文件编码；确认无本地修改后可执行 git restore -- publish/package-archive.go。'
    }

    Write-Host "正在创建 $archivePath..."
    & go run -buildvcs=false $archiveToolToRun -source $stageDir -output $archivePath
    Assert-ExitCode 'create Linux tar.gz'
    if (-not (Test-Path -LiteralPath $archivePath -PathType Leaf)) {
        throw "归档文件未生成: $archivePath"
    }

    # 仅清理本脚本的历史归档和旧版 dist/supervisor 中间目录。
    # 不删除用户自己放在 dist 下的其他文件。
    Get-ChildItem -LiteralPath $outputRoot -File |
        Where-Object {
            $_.Name -match '^middle-platform-.*-linux-(amd64|arm64)\.(zip|tar\.gz)$' -and
            $_.FullName -ne $archivePath
        } |
        Remove-Item -Force

    $legacyDir = Join-Path $outputRoot 'supervisor'
    if (Test-Path -LiteralPath $legacyDir) {
        Remove-Item -LiteralPath $legacyDir -Recurse -Force
    }

    Write-Host ''
    Write-Host "打包完成: $archivePath"
    if ($Service -eq 'all') {
        if ($SkipFrontend) {
            Write-Host '归档目录: bin/（6 个后端可执行文件）'
        } else {
            Write-Host '归档目录: bin/（6 个后端可执行文件）、admin/ 和 analytics-web/'
        }
    } else {
        Write-Host "归档目录: 仅包含 $Service 相关产物"
    }
    Write-Host ("总耗时: {0:N1}s" -f $buildTimer.Elapsed.TotalSeconds)
    Write-Host '所有 Linux 可执行文件均设置为 0755 权限。'

}
# 无论前端或后端构建是否成功，都恢复进程原有的 Go 环境变量。
finally {
    [Environment]::SetEnvironmentVariable('GOOS', $originalGoOS, 'Process')
    [Environment]::SetEnvironmentVariable('GOARCH', $originalGoArch, 'Process')
    [Environment]::SetEnvironmentVariable('CGO_ENABLED', $originalCgo, 'Process')
    [Environment]::SetEnvironmentVariable('GOWORK', $originalGoWork, 'Process')
    [Console]::OutputEncoding = $originalConsoleOutputEncoding
    $OutputEncoding = $originalOutputEncoding
    if (Test-Path -LiteralPath $stageDir) {
        Remove-Item -LiteralPath $stageDir -Recurse -Force
    }
}
