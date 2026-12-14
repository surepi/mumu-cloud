param([switch]$Configure, [switch]$PrepareProduction)

$ErrorActionPreference = 'Stop'

function Test-AgentFile([string]$Path) {
    return (-not [string]::IsNullOrWhiteSpace($Path)) -and [IO.Path]::IsPathRooted($Path) -and
        (Test-Path -LiteralPath $Path -PathType Leaf)
}

function Find-MuMuPair([string]$Location) {
    if ([string]::IsNullOrWhiteSpace($Location)) { return }
    $item = Get-Item -LiteralPath $Location.Trim().Trim('"') -ErrorAction SilentlyContinue
    if (-not $item) { return }
    $root = if ($item.PSIsContainer) { $item.FullName } else { $item.DirectoryName }
    if ((Split-Path -Leaf $root) -in @('shell', 'nx_main', 'tools', 'platform-tools')) {
        $root = Split-Path -Parent $root
    }
    $folders = @($root) + @('shell', 'nx_main', 'tools', 'platform-tools') | ForEach-Object {
        if ([System.IO.Path]::IsPathRooted($_)) { $_ } else { Join-Path $root $_ }
    }
    $manager = $folders | ForEach-Object { Join-Path $_ 'MuMuManager.exe' } |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    $adb = $folders | ForEach-Object { Join-Path $_ 'adb.exe' } |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } | Select-Object -First 1
    if ($manager -and $adb) {
        [pscustomobject]@{ Manager = $manager; ADB = $adb }
    }
}

function Search-MuMu {
    $locations = [System.Collections.Generic.List[string]]::new()
    foreach ($process in (Get-Process -ErrorAction SilentlyContinue | Where-Object { $_.ProcessName -like 'MuMu*' })) {
        $path = $process.Path
        for ($level = 0; $path -and $level -lt 4; $level++) {
            $locations.Add($path)
            $path = Split-Path -Parent $path
        }
    }

    $uninstall = @(
        'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*',
        'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*'
    )
    foreach ($entry in (Get-ItemProperty -Path $uninstall -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -match 'MuMu' })) {
        if ($entry.InstallLocation) {
            $locations.Add([Environment]::ExpandEnvironmentVariables($entry.InstallLocation))
        }
        if ($entry.DisplayIcon -match '^\s*"?(?<file>[^",]+?\.exe)') {
            $locations.Add([Environment]::ExpandEnvironmentVariables($Matches.file))
        }
    }

    $roots = @($env:ProgramFiles, [Environment]::GetEnvironmentVariable('ProgramFiles(x86)'), $env:LOCALAPPDATA)
    foreach ($drive in ([System.IO.DriveInfo]::GetDrives() | Where-Object { $_.DriveType -eq 'Fixed' -and $_.IsReady })) {
        $root = $drive.RootDirectory.FullName
        $roots += @($root, (Join-Path $root 'Program Files'), (Join-Path $root 'Program Files (x86)'))
    }
    foreach ($root in ($roots | Where-Object { $_ } | Select-Object -Unique)) {
        foreach ($directory in @($root, (Join-Path $root 'Netease'))) {
            $children = Get-ChildItem -LiteralPath $directory -Directory -Filter 'MuMu*' -ErrorAction SilentlyContinue
            foreach ($child in $children) {
                $locations.Add($child.FullName)
            }
        }
    }

    $seen = @{}
    foreach ($location in ($locations | Select-Object -Unique)) {
        $pair = Find-MuMuPair $location
        if ($pair -and -not $seen.ContainsKey($pair.Manager)) {
            $seen[$pair.Manager] = $true
            $pair
        }
    }
}

function Choose-MuMu {
    Write-Host '正在扫描本机 MuMu 安装位置…'
    $pairs = @(Search-MuMu)
    if ($pairs.Count -eq 1) { return $pairs[0] }
    if ($pairs.Count -gt 1) {
        for ($i = 0; $i -lt $pairs.Count; $i++) {
            Write-Host ('[{0}] {1}' -f ($i + 1), $pairs[$i].Manager)
        }
        while ($true) {
            [int]$index = 0
            $selected = Read-Host '输入安装位置前的数字'
            if ([int]::TryParse($selected, [ref]$index) -and $index -ge 1 -and $index -le $pairs.Count) {
                return $pairs[$index - 1]
            }
            Write-Host '请输入列表中的数字。'
        }
    }
    while ($true) {
        $path = Read-Host '未自动找到 MuMu。请输入 MuMu 安装目录或 MuMuManager.exe 的路径（留空退出）'
        if (-not $path.Trim()) { throw '已退出配置。' }
        $pair = Find-MuMuPair $path
        if ($pair) { return $pair }
        Write-Host '该位置没有找到同一安装中的 MuMuManager.exe 和 adb.exe。'
    }
}

function Set-AgentOption($Config, [string]$Name, $Value) {
    $Config | Add-Member -NotePropertyName $Name -NotePropertyValue $Value -Force
}

function Import-ExistingAgentConfig($Config) {
    $task = Get-ScheduledTask -TaskName 'MuMu Cloud Agent' -TaskPath '\' -ErrorAction SilentlyContinue
    foreach ($action in $task.Actions) {
        if (-not $action.WorkingDirectory) { continue }
        $previousPath = Join-Path $action.WorkingDirectory 'agent.json'
        if (-not (Test-AgentFile $previousPath)) { continue }
        try {
            $previous = Get-Content -LiteralPath $previousPath -Encoding UTF8 -Raw | ConvertFrom-Json
        } catch {
            Write-Warning '无法读取旧 Agent 配置，将使用安装包配置。'
            continue
        }
        if ($previous.mode -eq 'local_mumu' -and
            ([string]$previous.server_url).TrimEnd('/') -eq ([string]$Config.server_url).TrimEnd('/') -and
            $previous.token -ceq $Config.token) {
            Set-AgentOption $previous 'auto_discover' $true
            $bundledServer = Join-Path $PSScriptRoot 'scrcpy-server-v3.3.4'
            if (Test-AgentFile $bundledServer) { Set-AgentOption $previous 'scrcpy_server' $bundledServer }
            Write-Host '已沿用同一主站的实例绑定、状态目录和功能设置。'
            return $previous
        }
    }
    return $Config
}

function Invoke-AgentProbe([string]$Agent, [string]$Arguments, [int]$TimeoutMs) {
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.FileName = $Agent
    $start.Arguments = $Arguments
    $start.WorkingDirectory = Split-Path -Parent $Agent
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = [Text.Encoding]::UTF8
    $start.StandardErrorEncoding = [Text.Encoding]::UTF8
    $process = [Diagnostics.Process]::new()
    $process.StartInfo = $start
    try {
        if (-not $process.Start()) { throw '无法启动 Agent 探测进程。' }
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit($TimeoutMs)) {
            try { $process.Kill() } catch [InvalidOperationException] {}
            [void]$process.WaitForExit(3000)
            return [pscustomobject]@{ TimedOut = $true }
        }
        if (-not [Threading.Tasks.Task]::WaitAll([Threading.Tasks.Task[]]@($stdout, $stderr), 3000)) {
            throw '读取 Agent 探测输出超时。'
        }
        [pscustomobject]@{
            TimedOut = $false
            ExitCode = $process.ExitCode
            Output = $stdout.Result
            Error = ([string]$stderr.Result).Trim()
        }
    } finally {
        $process.Dispose()
    }
}

function Get-MuMuInventory([string]$Agent, $Config) {
    $temp = Join-Path ([System.IO.Path]::GetTempPath()) ('mumu-discover-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $temp | Out-Null
    try {
        $probe = Join-Path $temp 'agent.json'
        # The local discovery probe needs only the MuMu and state paths.
        $local = @{ mode = 'local_mumu'; adb_path = $Config.adb_path; manager_path = $Config.manager_path; adb_state_dir = $Config.adb_state_dir }
        [IO.File]::WriteAllText($probe, ($local | ConvertTo-Json -Depth 4), [Text.UTF8Encoding]::new($false))
        $argsForAgent = '--config "{0}" --discover' -f $probe
        $result = Invoke-AgentProbe $Agent $argsForAgent 15000
        if ($result.TimedOut) { throw 'MuMu 实例扫描超时。' }
        if ($null -ne $result.ExitCode -and $result.ExitCode -ne 0) {
            throw ('MuMu 实例扫描失败（退出码 {0}）。{1}' -f $result.ExitCode, $result.Error)
        }
        $json = ([string]$result.Output).Trim()
        if (-not $json.StartsWith('[') -or -not $json.EndsWith(']')) {
            throw 'MuMu 实例扫描未返回有效的实例数组。'
        }
        foreach ($instance in (ConvertFrom-Json -InputObject $json)) {
            $instance
        }
    } finally {
        Remove-Item -LiteralPath $temp -Recurse -Force
    }
}

function Test-ProductionVideo([string]$Agent, $Config, $Bindings) {
    $temp = Join-Path ([IO.Path]::GetTempPath()) ('mumu-production-check-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $temp | Out-Null
    try {
        $probe = Join-Path $temp 'local-check.json'
        $local = @{
            mode = 'local_mumu'
            adb_path = $Config.adb_path
            manager_path = $Config.manager_path
            adb_state_dir = (Join-Path $temp 'state')
            scrcpy_server = $Config.scrcpy_server
            local_instances = @($Bindings)
        }
        [IO.File]::WriteAllText($probe, ($local | ConvertTo-Json -Depth 8), [Text.UTF8Encoding]::new($false))
        $failed = 0
        foreach ($binding in $Bindings) {
            $index = [string]$binding.index
            if ($index -notmatch '^[0-9]{1,32}$') { throw '生产实例编号无效。' }
            $arguments = '--config "{0}" --check {1}' -f $probe, $index
            $probeResult = Invoke-AgentProbe $Agent $arguments 35000
            if ($probeResult.TimedOut) {
                $failed++
                Write-Host ('#{0} 本机视频检查超时。' -f $index)
                continue
            }
            if ($null -ne $probeResult.ExitCode -and $probeResult.ExitCode -ne 0) {
                $failed++
                Write-Host ('#{0} 本机视频检查失败（退出码 {1}）。{2}' -f $index, $probeResult.ExitCode, $probeResult.Error)
                continue
            }
            $result = ConvertFrom-Json -InputObject $probeResult.Output
            if ($result.codec -ne 'h264' -or [string]$result.index -ne $index) {
                $failed++
                Write-Host ('#{0} 未收到预期的 H.264 结果。' -f $index)
                continue
            }
            Write-Host ('#{0} 收到本机 H.264 关键帧。' -f $index)
        }
        if ($failed -gt 0) { throw ('{0} 台生产实例的本机视频未通过检查。' -f $failed) }
    } finally {
        Remove-Item -LiteralPath $temp -Recurse -Force
    }
}

function Choose-Bindings($Inventory, $Existing) {
    Write-Host '发现以下 MuMu 实例：'
    foreach ($instance in $Inventory) {
        Write-Host ('{0}  {1}  [{2}]' -f $instance.index, $instance.name, $instance.state)
    }
    $available = @{}
    foreach ($instance in $Inventory) { $available[[string]$instance.index] = $instance }
    while ($true) {
        $selection = Read-Host '输入要接入的实例编号，多个编号用逗号分隔（留空退出）'
        if (-not $selection.Trim()) { throw '已退出配置。' }
        $indices = @($selection.Trim() -split '[,，\s]+' | Select-Object -Unique)
        if (@($indices | Where-Object { -not $available.ContainsKey($_) }).Count -eq 0) { break }
        Write-Host '请输入列表中显示的实例编号。'
    }
    foreach ($number in $indices) {
        $instance = $available[$number]
        $old = $Existing | Where-Object {
            $_.index -eq $instance.index -and $_.created_timestamp -eq $instance.created_timestamp
        } | Select-Object -First 1
        $id = if ($old) { $old.id } else { 'mumu-{0}-{1}' -f $number, $instance.created_timestamp }
        [pscustomobject]@{ id = [string]$id; index = [string]$number; created_timestamp = [string]$instance.created_timestamp }
    }
}

$agent = Join-Path $PSScriptRoot 'mumu-agent-windows-amd64.exe'
$configName = if ($PrepareProduction) { 'agent-production.json' } else { 'agent.json' }
$configPath = Join-Path $PSScriptRoot $configName
if (-not (Test-Path -LiteralPath $agent -PathType Leaf)) { throw '缺少 Windows Agent EXE。请完整解压部署包。' }
if (-not (Test-Path -LiteralPath $configPath -PathType Leaf)) { throw '缺少部署包中的 agent.json。' }
$config = Get-Content -LiteralPath $configPath -Encoding UTF8 -Raw | ConvertFrom-Json
if ($config.mode -ne 'local_mumu' -or -not ([string]$config.server_url).StartsWith('https://') -or
    ([string]$config.token) -notmatch '^[A-Za-z0-9_-]{32,100}$') {
    throw 'agent.json 缺少主站 HTTPS 地址或有效主机令牌。'
}

if ($config.auto_discover -and -not $Configure -and -not $PrepareProduction) {
    $config = Import-ExistingAgentConfig $config
}

if ($Configure -or -not (Test-AgentFile $config.adb_path) -or -not (Test-AgentFile $config.manager_path)) {
    $selected = Choose-MuMu
    Set-AgentOption $config 'adb_path' $selected.ADB
    Set-AgentOption $config 'manager_path' $selected.Manager
}
if (-not (Test-AgentFile $config.scrcpy_server)) {
    Set-AgentOption $config 'scrcpy_server' (Join-Path $PSScriptRoot 'scrcpy-server-v3.3.4')
}
if (-not (Test-AgentFile $config.scrcpy_server)) {
    throw '缺少 scrcpy-server-v3.3.4。请完整解压部署包。'
}
if (-not $config.adb_state_dir -or -not [IO.Path]::IsPathRooted([string]$config.adb_state_dir) -or
    (-not (Test-Path -LiteralPath $config.adb_state_dir -PathType Container) -and
        -not (Test-Path -LiteralPath (Split-Path -Parent $config.adb_state_dir) -PathType Container))) {
    Set-AgentOption $config 'adb_state_dir' (Join-Path $PSScriptRoot 'state')
}

$inventory = @(Get-MuMuInventory $agent $config)
if ($inventory.Count -eq 0 -and (-not $config.auto_discover -or $Configure -or $PrepareProduction)) {
    throw 'MuMu 多开器暂无实例，请先创建实例。'
}
$bound = @($config.local_instances | Where-Object { $_ -ne $null })
$changed = @($bound | Where-Object {
    $prior = $_
    -not ($inventory | Where-Object { $_.index -eq $prior.index -and $_.created_timestamp -eq $prior.created_timestamp })
})
if ($PrepareProduction) {
    if ($bound.Count -eq 0 -or $changed.Count -gt 0) {
        $changedIds = ($changed | ForEach-Object { $_.id }) -join ', '
        throw "生产实例绑定核对失败。请检查索引及创建时间：$changedIds"
    }
    Test-ProductionVideo $agent $config $bound
} elseif ($config.auto_discover -and -not $Configure) {
    foreach ($binding in $changed) {
        Write-Warning ('MuMu 实例 #{0} 未匹配原绑定，保留原记录并按实际清单上报。' -f $binding.index)
    }
    Write-Host '已启用新实例自动上报。'
} elseif ($Configure -or $bound.Count -eq 0 -or $changed.Count -gt 0) {
    $chosen = @(Choose-Bindings $inventory $bound)
    Set-AgentOption $config 'local_instances' $chosen
} else {
    Write-Host ('沿用已核对的 {0} 台 MuMu 实例。' -f $bound.Count)
}

$pending = Join-Path $PSScriptRoot ('agent-' + [guid]::NewGuid().ToString('N') + '.tmp')
$backup = $pending + '.previous'
try {
    [IO.File]::WriteAllText($pending, ($config | ConvertTo-Json -Depth 32), [Text.UTF8Encoding]::new($false))
    [IO.File]::Replace($pending, $configPath, $backup)
    Remove-Item -LiteralPath $backup -Force
} finally {
    if (Test-Path -LiteralPath $pending) { Remove-Item -LiteralPath $pending -Force }
}

if ($PrepareProduction) {
    Write-Output ('{0} 台生产实例的本机视频检查通过。已保存 MuMu 路径，等待 VPS 侧采集交接。' -f $bound.Count)
    return
}

& (Join-Path $PSScriptRoot 'install-windows-task.ps1') -AgentPath $agent -ConfigPath $configPath -Start
