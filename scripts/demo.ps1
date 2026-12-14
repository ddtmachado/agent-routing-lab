[CmdletBinding()]
param(
    [switch]$Smoke,
    [string]$Config = "configs\offline.yaml"
)

$ErrorActionPreference = "Stop"
$root = Split-Path $PSScriptRoot -Parent
Push-Location $root
$children = [System.Collections.Generic.List[System.Diagnostics.Process]]::new()
$previousBackend = $env:LAB_ROUTING_BACKEND
try {
    if ($Smoke) {
        if (($previousBackend -and $previousBackend -ne "mock") -or $Config -ne "configs\offline.yaml") {
            throw "-Smoke requires the offline profile and mock backend; no paid calls are made"
        }
        $env:LAB_ROUTING_BACKEND = "mock"
    }
    New-Item -ItemType Directory -Force bin, logs | Out-Null
    go build -o .\bin\orchestrator.exe .\cmd\orchestrator
    if ($LASTEXITCODE -ne 0) { throw "Orchestrator build failed" }
    go build -o .\bin\sample-agent.exe .\cmd\sample-agent
    if ($LASTEXITCODE -ne 0) { throw "Sample agent build failed" }
    # Avoid mistaking an unrelated existing listener for one of our processes.
    foreach ($port in @(8080, 8081, 8082, 8083, 9081)) {
        $probe = [System.Net.Sockets.TcpListener]::new([System.Net.IPAddress]::Loopback, $port)
        try { $probe.Start() }
        finally { $probe.Stop() }
    }
    function Start-LabProcess([string]$Executable, [string[]]$Arguments, [string]$Name) {
        $process = Start-Process -FilePath $Executable -ArgumentList $Arguments -WorkingDirectory $root -PassThru `
            -RedirectStandardOutput (Join-Path $root "logs\$Name.out.log") `
            -RedirectStandardError (Join-Path $root "logs\$Name.err.log")
        $children.Add($process)
    }
    function Wait-LabEndpoint([string]$Url) {
        for ($i = 0; $i -lt 100; $i++) {
            foreach ($child in $children) {
                if ($child.HasExited) { throw "Child process exited; inspect logs" }
            }
            try {
                $response = Invoke-WebRequest $Url -TimeoutSec 1 -UseBasicParsing
                if ($response.StatusCode -in @(200, 204)) { return }
            }
            catch { Start-Sleep -Milliseconds 100 }
        }
        throw "Endpoint did not become ready: $Url"
    }
    Start-LabProcess ".\bin\sample-agent.exe" @("-role", "go", "-http", "127.0.0.1:8081", "-grpc", "127.0.0.1:9081") "go"
    Start-LabProcess ".\bin\sample-agent.exe" @("-role", "architecture", "-http", "127.0.0.1:8082") "architecture"
    Start-LabProcess ".\bin\sample-agent.exe" @("-role", "general", "-http", "127.0.0.1:8083") "general"
    foreach ($port in @(8081, 8082, 8083)) { Wait-LabEndpoint "http://127.0.0.1:$port/.well-known/agent-card.json" }
    # Quote a supplied configuration path so Start-Process also accepts spaces.
    Start-LabProcess ".\bin\orchestrator.exe" @("-config", "`"$Config`"") "orchestrator"
    Wait-LabEndpoint "http://127.0.0.1:8080/healthz"
    if ($Smoke) {
        foreach ($case in @(
            @{ message = "Go error handling"; agent = "go"; transport = "GRPC"; reason = "" },
            @{ message = "Explain architecture"; agent = "architecture"; transport = "JSONRPC"; reason = "" },
            @{ message = "Tell me a recipe"; agent = "general"; transport = "JSONRPC"; reason = "out_of_scope" },
            @{ message = "ambiguous Go request"; agent = "general"; transport = "JSONRPC"; reason = "low_confidence" }
        )) {
            $body = @{ message = $case.message } | ConvertTo-Json -Compress
            $result = Invoke-RestMethod "http://127.0.0.1:8080/v1/messages" -Method Post -ContentType "application/json" -Body $body
            if ($result.agent_id -ne $case.agent -or $result.transport -ne $case.transport -or `
                [string]$result.routing.fallback_reason -ne $case.reason -or $result.routing.backend -ne "mock" -or `
                -not $result.answer.StartsWith("Curated")) {
                throw "Unexpected smoke response: $($result | ConvertTo-Json -Depth 10 -Compress)"
            }
            Write-Output ("PASS agent={0} transport={1} fallback={2}" -f $result.agent_id, $result.transport, $case.reason)
        }
    }
    else {
        Write-Output "Four processes ready at http://127.0.0.1:8080. Ctrl+C stops them; logs are in .\logs."
        while ($true) {
            foreach ($child in $children) { if ($child.HasExited) { throw "Child process exited; inspect logs" } }
            Start-Sleep -Seconds 1
        }
    }
}
finally {
    $env:LAB_ROUTING_BACKEND = $previousBackend
    foreach ($child in $children) {
        if (-not $child.HasExited) { Stop-Process -Id $child.Id -ErrorAction Continue }
        $child.Dispose()
    }
    Pop-Location
}
