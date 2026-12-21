[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Previous,
    [Parameter(Mandatory)][string]$Candidate,
    [string]$Project,
    [string]$Snapshot,
    [string]$Run,
    [string]$OutputDirectory = [IO.Path]::GetTempPath()
)

$ErrorActionPreference = 'Stop'
if (!$Project) { $Project = $PSScriptRoot }
$projectDir = (Resolve-Path -LiteralPath $Project).Path
$oldExe = (Get-Item -LiteralPath $Previous).FullName
$newExe = (Get-Item -LiteralPath $Candidate).FullName
# .NET resolves a relative path against the process directory, which `cd` in a
# PowerShell session does not change. Resolve it against $PWD up front.
$OutputDirectory = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputDirectory)
$folder = Join-Path $OutputDirectory ('onebase-upgrade-' + [guid]::NewGuid().ToString('N'))
[void][IO.Directory]::CreateDirectory($folder)
$folder = (Resolve-Path -LiteralPath $folder).Path
Write-Output "Reports: $folder"

if ($Snapshot) {
    $seed = (Get-Item -LiteralPath $Snapshot).FullName
} else {
    $seed = Join-Path $folder 'seed.db'
    & $oldExe migrate --project $projectDir --sqlite $seed
    if ($LASTEXITCODE -ne 0) { throw "Creating the sample database failed: $LASTEXITCODE" }
}

$failed = $false
$filterArgs = @()
if ($Run) { $filterArgs = @('--run', $Run) }
$engines = [ordered]@{previous = $oldExe; candidate = $newExe}
foreach ($label in $engines.Keys) {
    $exe = $engines[$label]
    $database = Join-Path $folder ($label + '.db')
    $report = Join-Path $folder ($label + '.xml')
    Copy-Item -LiteralPath $seed -Destination $database
    $version = & $exe --version
    if ($LASTEXITCODE -ne 0) { throw "Reading $label version failed" }
    $identity = "$label | $version | SHA256 $((Get-FileHash -LiteralPath $exe).Hash)"
    Write-Output $identity
    $identity | Set-Content -LiteralPath (Join-Path $folder ($label + '.txt')) -Encoding UTF8
    & $exe test --project $projectDir --sqlite $database @filterArgs --format junit --out $report
    $exitCode = $LASTEXITCODE
    if ($exitCode -ne 0) { $failed = $true }
    if (!(Test-Path -LiteralPath $report)) {
        Write-Warning "$label | $version | exit $exitCode | missing JUnit report"
        $failed = $true
        continue
    }
    $xml = New-Object System.Xml.XmlDocument
    $xml.Load($report)
    $cases = $xml.SelectNodes('/testsuites/testsuite/testcase')
    if ($cases.Count -eq 0) {
        Write-Warning "$label | $version | no matching scenarios"
        $failed = $true
    }
    foreach ($case in $cases) {
        $issue = $case.SelectSingleNode('failure|error')
        if ($issue) {
            Write-Output "$label | $version | $($case.GetAttribute('name')) | FAIL | $($issue.InnerText)"
            $failed = $true
        } else {
            Write-Output "$label | $version | $($case.GetAttribute('name')) | OK"
        }
    }
}
if ($failed) { exit 1 }
exit 0
