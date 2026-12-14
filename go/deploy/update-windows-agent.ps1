param(
    [Parameter(Mandatory)][string]$AgentPath,
    [Parameter(Mandatory)][string]$ConfigPath
)

$ErrorActionPreference = 'Stop'
$versionPattern = '^go-(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})$'
$maxBinary = 64MB
$taskName = 'MuMu Cloud Agent'
$taskPath = '\'
$directory = Split-Path -Parent $AgentPath
$updateDir = Join-Path $directory '.agent-update'
$logs = Join-Path $directory 'logs'
$journal = Join-Path $updateDir 'pending.json'
$rejected = Join-Path $updateDir 'rejected'
$updateKeyPath = Join-Path $PSScriptRoot 'agent-update-key.xml'
$candidate = Join-Path $updateDir 'candidate.exe'
$backup = Join-Path $updateDir 'rollback.exe'
$discarded = Join-Path $updateDir 'failed.exe'
$utf8 = [Text.UTF8Encoding]::new($false)

function Write-UpdateLog([string]$Message) {
    Add-Content -LiteralPath (Join-Path $logs 'agent-update.log') -Encoding UTF8 -Value ('{0:o} {1}' -f (Get-Date), $Message)
}

function Read-SignedRelease([string]$Document, [string]$PublicKey) {
    if ($Document.Length -gt 8192) { throw 'Agent 更新清单太大。' }
    $envelope = ConvertFrom-Json -InputObject $Document
    $payload = [Convert]::FromBase64String([string]$envelope.payload)
    $signature = [Convert]::FromBase64String([string]$envelope.signature)
    $rsa = [Security.Cryptography.RSA]::Create()
    try {
        $rsa.FromXmlString($PublicKey)
        if (-not $rsa.VerifyData($payload, $signature,
            [Security.Cryptography.HashAlgorithmName]::SHA256, [Security.Cryptography.RSASignaturePadding]::Pkcs1)) {
            throw 'Agent 更新签名无效。'
        }
    } finally {
        $rsa.Dispose()
    }
    $release = ConvertFrom-Json -InputObject ($utf8.GetString($payload))
    if ($release.version -cnotmatch $versionPattern -or $release.sha256 -cnotmatch '^[0-9a-f]{64}$' -or
        ($release.size -isnot [int] -and $release.size -isnot [long]) -or
        $release.size -le 0 -or $release.size -gt $maxBinary) {
        throw 'Agent 更新清单内容无效。'
    }
    return $release
}

function Invoke-UpdateRequest([string]$Method, [string]$Path, [string]$Body = '', [int]$Seconds = 7) {
    $request = [Net.Http.HttpRequestMessage]::new([Net.Http.HttpMethod]::new($Method), $Path)
    $deadline = [Threading.CancellationTokenSource]::new([TimeSpan]::FromSeconds($Seconds))
    try {
        if ($Body) { $request.Content = [Net.Http.StringContent]::new($Body, $utf8, 'application/json') }
        $client.SendAsync($request, $deadline.Token).GetAwaiter().GetResult()
    } finally {
        $request.Dispose()
        $deadline.Dispose()
    }
}

function Get-AgentTask {
    $task = Get-ScheduledTask -TaskName $taskName -TaskPath $taskPath -ErrorAction SilentlyContinue
    if ($task -and @($task.Actions).Count -eq 1 -and $task.Actions[0].Execute -eq $AgentPath -and
        $task.Actions[0].Arguments -eq ('--config "{0}" --background' -f $ConfigPath)) {
        return $task
    }
}

function Start-AgentIfEnabled {
    $task = Get-AgentTask
    if ($task -and $task.State -ne 'Disabled') {
        Start-ScheduledTask -TaskName $taskName -TaskPath $taskPath
    }
}

function Replace-AgentBinary([string]$Source, [string]$SaveOld) {
    $task = Get-AgentTask
    if (-not $task -or $task.State -eq 'Disabled') { throw 'Agent 后台任务已停用或更改。' }
    Stop-ScheduledTask -TaskName $taskName -TaskPath $taskPath
    for ($attempt = 0; $attempt -lt 12; $attempt++) {
        try {
            [IO.File]::Replace($Source, $AgentPath, $SaveOld, $true)
            return
        } catch [IO.IOException] {
            if ($attempt -eq 11) { throw }
            Start-Sleep -Milliseconds 250
        }
    }
}

function Test-NewAgentHeartbeat($Update) {
    $reply = Invoke-UpdateRequest 'GET' 'status' '' 4
    try {
        if ([int]$reply.StatusCode -ne 200) { return $false }
        $status = ConvertFrom-Json -InputObject ($reply.Content.ReadAsStringAsync().GetAwaiter().GetResult())
        return $status.online -and $status.version -ceq $Update.target -and $status.run_id -and
            $status.run_id -cne $Update.run_id -and (-not $Update.discovery_ok -or $status.discovery_ok)
    } finally {
        $reply.Dispose()
    }
}

function Release-UpdateClaim([string]$Claim) {
    if ($Claim -cnotmatch '^[0-9a-f]{32}$') { return }
    try {
        $reply = Invoke-UpdateRequest 'DELETE' "claim/$Claim" '' 4
        $reply.Dispose()
    } catch {
        Write-UpdateLog '无法立即结束更新窗口，主站会自动结束该窗口。'
    }
}

function Clear-UpdateJournal {
    foreach ($path in @($candidate, $backup, $discarded, $journal)) {
        if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path -Force }
    }
}

function Restore-AgentBinary($Update) {
    Replace-AgentBinary $backup $discarded
    [IO.File]::WriteAllText($rejected, [string]$Update.target, $utf8)
    Write-UpdateLog ('已回退失败版本 {0}。' -f $Update.target)
    Start-AgentIfEnabled
    Clear-UpdateJournal
}

function Recover-PendingUpdate {
    if (-not (Test-Path -LiteralPath $journal -PathType Leaf)) { return }
    $update = Get-Content -LiteralPath $journal -Raw -Encoding UTF8 | ConvertFrom-Json
    try {
        if (Test-Path -LiteralPath $backup -PathType Leaf) {
            if (Test-NewAgentHeartbeat $update) {
                Clear-UpdateJournal
            } else {
                Restore-AgentBinary $update
            }
        } else {
            Start-AgentIfEnabled
            Clear-UpdateJournal
        }
    } finally {
        Release-UpdateClaim $update.id
    }
}

function Install-AvailableUpdate {
    $task = Get-AgentTask
    if (-not $task -or $task.State -ne 'Running') { return }
    $current = ([string](& $AgentPath --version)).Trim()
    if ($LASTEXITCODE -ne 0 -or $current -cnotmatch $versionPattern) { throw '无法读取当前 Agent 版本。' }

    $manifest = Invoke-UpdateRequest 'GET' 'release'
    try {
        if ([int]$manifest.StatusCode -eq 204) { return }
        [void]$manifest.EnsureSuccessStatusCode()
        $key = [IO.File]::ReadAllText($updateKeyPath)
        $release = Read-SignedRelease ($manifest.Content.ReadAsStringAsync().GetAwaiter().GetResult()) $key
    } finally {
        $manifest.Dispose()
    }
    if ([version]($release.version.Substring(3)) -le [version]($current.Substring(3))) { return }
    if ((Test-Path -LiteralPath $rejected -PathType Leaf) -and
        [IO.File]::ReadAllText($rejected) -ceq $release.version) { return }

    if (-not (Test-Path -LiteralPath $candidate -PathType Leaf) -or
        (Get-Item -LiteralPath $candidate).Length -ne $release.size -or
        (Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash -ne $release.sha256) {
        $binary = Invoke-UpdateRequest 'GET' ('binary/' + $release.version) '' 100
        try {
            [void]$binary.EnsureSuccessStatusCode()
            $data = $binary.Content.ReadAsByteArrayAsync().GetAwaiter().GetResult()
        } finally {
            $binary.Dispose()
        }
        if ($data.Length -ne $release.size) { throw 'Agent 更新文件大小不匹配。' }
        [IO.File]::WriteAllBytes($candidate, $data)
        if ((Get-FileHash -LiteralPath $candidate -Algorithm SHA256).Hash -ne $release.sha256) {
            Remove-Item -LiteralPath $candidate -Force
            throw 'Agent 更新文件校验失败。'
        }
    }

    $request = @{ current = $current; target = $release.version } | ConvertTo-Json -Compress
    $reply = Invoke-UpdateRequest 'POST' 'claim' $request
    try {
        if ([int]$reply.StatusCode -eq 409) { return }
        [void]$reply.EnsureSuccessStatusCode()
        $update = ConvertFrom-Json -InputObject ($reply.Content.ReadAsStringAsync().GetAwaiter().GetResult())
    } finally {
        $reply.Dispose()
    }
    $confirmed = $false
    try {
        $update | Add-Member -NotePropertyName target -NotePropertyValue $release.version
        $pending = $journal + '.tmp'
        [IO.File]::WriteAllText($pending, ($update | ConvertTo-Json -Compress), $utf8)
        [IO.File]::Move($pending, $journal)
        Replace-AgentBinary $candidate $backup
        Start-AgentIfEnabled
        $clock = [Diagnostics.Stopwatch]::StartNew()
        while ($clock.Elapsed.TotalSeconds -lt 45) {
            try {
                if (Test-NewAgentHeartbeat $update) {
                    $confirmed = $true
                    Write-UpdateLog ('已更新 Agent {0}，收到新版本心跳。' -f $update.target)
                    Clear-UpdateJournal
                    return
                }
            } catch [System.Net.Http.HttpRequestException] {} catch [OperationCanceledException] {}
            Start-Sleep -Seconds 2
        }
        throw '等待新版 Agent 心跳超时。'
    } catch {
        if (-not $confirmed) {
            if (Test-Path -LiteralPath $backup -PathType Leaf) {
                Restore-AgentBinary $update
            } else {
                Start-AgentIfEnabled
            }
        }
        throw
    } finally {
        Release-UpdateClaim $update.id
    }
}

if (-not (Get-AgentTask | Where-Object { $_.State -ne 'Disabled' })) { return }
New-Item -ItemType Directory -Path $updateDir, $logs -Force | Out-Null
$lock = $null
$client = $null
try {
    $lock = [IO.File]::Open((Join-Path $updateDir 'updater.lock'), [IO.FileMode]::OpenOrCreate,
        [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    $config = Get-Content -LiteralPath $ConfigPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $origin = [uri]$config.server_url
    if (-not $origin.IsAbsoluteUri -or $origin.Scheme -ne 'https' -or $origin.UserInfo -or
        $origin.AbsolutePath -ne '/' -or $origin.Query -or $origin.Fragment -or
        $config.token -cnotmatch '^[A-Za-z0-9_-]{32,100}$') {
        throw 'Agent 更新地址或主机令牌无效。'
    }
    Add-Type -AssemblyName System.Net.Http
    [Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $client.BaseAddress = [uri]::new($origin, '/agent/v1/updates/')
    $client.MaxResponseContentBufferSize = $maxBinary
    $client.DefaultRequestHeaders.Authorization = [Net.Http.Headers.AuthenticationHeaderValue]::new('Bearer', $config.token)
    Recover-PendingUpdate
    Install-AvailableUpdate
} catch {
    Write-UpdateLog $_.Exception.Message
    exit 1
} finally {
    if ($null -ne $client) { $client.Dispose() }
    if ($null -ne $lock) { $lock.Dispose() }
}
