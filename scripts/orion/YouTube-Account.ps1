# Run on Windows with the Orion player installed. No login page or HTTP
# authentication endpoint is exposed on the LAN.
param(
 [Parameter(Mandatory=$true)][string]$Station,
 [Parameter(Mandatory=$true)][string]$PlayerRoot,
 [Parameter(Mandatory=$true)][string]$Key,
 [string]$Python='python.exe',
 [string]$Ssh='C:/Program Files/Git/usr/bin/ssh.exe',
 [int]$Port=2222,
 [string]$AgentFile='',
 [switch]$Connect,
 [switch]$ExistingProfile
)
$ErrorActionPreference='Stop'
$player=(Resolve-Path -LiteralPath $PlayerRoot).Path
$identity=(Resolve-Path -LiteralPath $Key).Path
$client=Join-Path $PSScriptRoot 'youtube_account.py'
if ($Station -notmatch '^[a-zA-Z0-9][a-zA-Z0-9.-]{0,180}$' -or $Port -lt 1 -or $Port -gt 65535){throw 'Invalid station'}
$originalSocket=$env:SSH_AUTH_SOCK
$originalPid=$env:SSH_AGENT_PID
$temporary=$false
$bin=Split-Path -Parent $Ssh
try {
 if ($AgentFile -and (Test-Path -LiteralPath $AgentFile)) {
  $env:SSH_AUTH_SOCK=(Get-Content -Raw -LiteralPath $AgentFile).Trim()
 }
 # Windows PowerShell 5 treats a missing agent on stderr as a terminating
 # error with ErrorActionPreference=Stop. Inspect only the probe exit code.
 $agentAvailable = & {
  $ErrorActionPreference='Continue'
  & "$bin/ssh-add.exe" -l *> $null
  return ($LASTEXITCODE -eq 0)
 }
 if (!$agentAvailable){
  if ($Connect) {throw 'Unlock the SSH key in an interactive session first'}
  $info=(& "$bin/ssh-agent.exe" -s -t 900) -join ' '
  $env:SSH_AUTH_SOCK=([regex]::Match($info,'SSH_AUTH_SOCK=([^;]+);')).Groups[1].Value
  $env:SSH_AGENT_PID=([regex]::Match($info,'SSH_AGENT_PID=(\d+);')).Groups[1].Value
  if (!$env:SSH_AUTH_SOCK -or !$env:SSH_AGENT_PID){throw 'No SSH agent'}
  $temporary=$true
  & "$bin/ssh-add.exe" -t 900 $identity
  if($LASTEXITCODE -ne 0){throw 'Could not unlock SSH key'}
 }
 $parameters=@($client,'--player',$player,'--key',$identity,'--host',$Station,'--port',$Port,'--ssh',$Ssh)
 if($ExistingProfile){$parameters+='--existing'}
 if($Connect){$parameters+='--connect'}
 & $Python @parameters
 if($LASTEXITCODE -ne 0){throw 'YouTube account helper failed'}
}finally{
 if ($temporary){ & "$bin/ssh-agent.exe" -k *> $null }
 $env:SSH_AUTH_SOCK=$originalSocket
 $env:SSH_AGENT_PID=$originalPid
}
