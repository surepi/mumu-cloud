param(
    [string]$AgentPath = (Join-Path $PSScriptRoot "mumu-agent-windows-amd64.exe"),
    [string]$ConfigPath = (Join-Path $PSScriptRoot "agent.json"),
    [switch]$Start,
    [ValidateSet('Pause', 'Resume')][string]$Control
)

$ErrorActionPreference = "Stop"
$taskName = 'MuMu Cloud Agent'
$updateTaskName = 'MuMu Cloud Agent Update'
$taskPath = '\'

function Stop-UpdateTask {
    Disable-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath | Out-Null
    Stop-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath
}

function Stop-AgentTask($Task) {
    Disable-ScheduledTask -TaskName $taskName -TaskPath $taskPath | Out-Null
    Stop-ScheduledTask -TaskName $taskName -TaskPath $taskPath
    # Older packages used a launcher that could leave its Agent process running.
    foreach ($action in $Task.Actions) {
        $legacy = [regex]::Match([string]$action.Arguments,
            '(?i)\s-File\s+"[^"]*\\run-windows-agent\.ps1"\s+-AgentPath\s+"(?<agent>[^"]+)"\s+-ConfigPath\s+"(?<config>[^"]+)"\s*$')
        if (-not $legacy.Success) { continue }
        $legacyAgent = $legacy.Groups['agent'].Value
        $escapedConfig = [regex]::Escape($legacy.Groups['config'].Value)
        $configArgument = '(?i)(?:^|\s)--config\s+(?:"{0}"|{0})(?:\s|$)' -f $escapedConfig
        $processes = Get-CimInstance Win32_Process -Filter "Name = 'mumu-agent-windows-amd64.exe'" |
            Where-Object { $_.ExecutablePath -eq $legacyAgent -and $_.CommandLine -match $configArgument }
        foreach ($entry in $processes) {
            $process = Get-Process -Id $entry.ProcessId -ErrorAction SilentlyContinue
            if (-not $process) { continue }
            try {
                # Match the process handle to the CIM record before terminating it.
                [void]$process.Handle
                if ($process.Path -ne $legacyAgent -or
                    [Math]::Abs(($process.StartTime - $entry.CreationDate).TotalSeconds) -gt 1) { continue }
                $process.Kill()
                if (-not $process.WaitForExit(5000)) { throw '旧 Agent 进程未能退出。' }
            } catch [InvalidOperationException] {
                if (-not $process.HasExited) { throw }
            } finally {
                $process.Dispose()
            }
        }
    }
}

$existing = Get-ScheduledTask -TaskName $taskName -TaskPath $taskPath -ErrorAction SilentlyContinue
$existingUpdate = Get-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath -ErrorAction SilentlyContinue
if ($Control) {
    if (-not $existing) { throw '未找到 MuMu Cloud Agent 后台任务，请先运行 install-agent.bat。' }
    if ($Control -eq 'Pause') {
        if ($existingUpdate) { Stop-UpdateTask }
        Stop-AgentTask $existing
        Write-Output 'Agent 已暂停，后台任务已禁用。'
    } else {
        Enable-ScheduledTask -TaskName $taskName -TaskPath $taskPath | Out-Null
        Start-ScheduledTask -TaskName $taskName -TaskPath $taskPath
        if ($existingUpdate) { Enable-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath | Out-Null }
        Write-Output 'Agent 已恢复，后台任务已启用。'
    }
    return
}

$agent = (Get-Item -LiteralPath $AgentPath).FullName
$config = (Get-Item -LiteralPath $ConfigPath).FullName
$account = [Security.Principal.WindowsIdentity]::GetCurrent().Name
$principal = New-ScheduledTaskPrincipal -UserId $account -LogonType Interactive
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $account
$watchdog = New-ScheduledTaskTrigger -Once -At ((Get-Date).AddMinutes(1)) -RepetitionInterval (New-TimeSpan -Minutes 5)
$arguments = '--config "{0}" --background' -f $config
$action = New-ScheduledTaskAction -Execute $agent -Argument $arguments -WorkingDirectory (Split-Path -Parent $agent)
$taskOptions = @{
    StartWhenAvailable = $true
    RestartCount = 10
    RestartInterval = (New-TimeSpan -Minutes 1)
    MultipleInstances = "IgnoreNew"
    ExecutionTimeLimit = [TimeSpan]::Zero
    AllowStartIfOnBatteries = $true
    DontStopIfGoingOnBatteries = $true
}
$settings = New-ScheduledTaskSettingsSet @taskOptions
$updater = Join-Path $PSScriptRoot 'update-windows-agent.ps1'
$updateKey = Join-Path $PSScriptRoot 'agent-update-key.xml'
$installUpdate = (Test-Path -LiteralPath $updater -PathType Leaf) -and (Test-Path -LiteralPath $updateKey -PathType Leaf)
if ($installUpdate) {
    $powershell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
    $updateArgs = '-NoProfile -NonInteractive -WindowStyle Hidden -ExecutionPolicy Bypass -File "{0}" -AgentPath "{1}" -ConfigPath "{2}"' -f $updater, $agent, $config
    $updateAction = New-ScheduledTaskAction -Execute $powershell -Argument $updateArgs -WorkingDirectory (Split-Path -Parent $agent)
    $updateTrigger = New-ScheduledTaskTrigger -Once -At ((Get-Date).AddMinutes(2)) -RepetitionInterval (New-TimeSpan -Minutes 15)
    $updateSettings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 5) -StartWhenAvailable -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries
}
$savedTask = if ($existing) { Export-ScheduledTask -TaskName $taskName -TaskPath $taskPath }
$savedUpdate = if ($existingUpdate) { Export-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath }
try {
    if ($existingUpdate) { Stop-UpdateTask }
    if ($existing) { Stop-AgentTask $existing }
    Register-ScheduledTask -TaskName $taskName -TaskPath $taskPath -Action $action -Trigger @($trigger, $watchdog) -Principal $principal -Settings $settings -Force | Out-Null
    if ($installUpdate) {
        Register-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath -Action $updateAction -Trigger $updateTrigger -Principal $principal -Settings $updateSettings -Force | Out-Null
    }
    if ($Start) { Start-ScheduledTask -TaskName $taskName -TaskPath $taskPath }
} catch {
    if ($savedUpdate) {
        Register-ScheduledTask -TaskName $updateTaskName -TaskPath $taskPath -Xml $savedUpdate -Force | Out-Null
    }
    if ($savedTask) {
        Register-ScheduledTask -TaskName $taskName -TaskPath $taskPath -Xml $savedTask -Force | Out-Null
        if ($existing.State -eq 'Running') { Start-ScheduledTask -TaskName $taskName -TaskPath $taskPath }
    }
    throw
}
Write-Output "MuMu Cloud Agent 已登记为 $account 的后台任务。日志位于安装目录的 logs。"
