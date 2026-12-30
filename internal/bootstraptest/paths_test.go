package bootstraptest

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInstallerPaths(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "A"), filepath.Join(root, "B")
	mkdir(t, a)
	mkdir(t, b)
	bin := "CLI Кириллица ' $literal"
	project := "проект ' $literal (тест)"
	mkdir(t, filepath.Join(b, bin))
	script, err := filepath.Abs("../../install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		fixture, err := os.ReadFile("testdata/fixture.go")
		if err != nil {
			t.Fatal(err)
		}
		buildDir := filepath.Join(b, bin)
		write(t, filepath.Join(buildDir, "fixture.go"), fixture, 0600)
		build := exec.Command("go", "build", "-o", "onebase.exe", "fixture.go")
		build.Dir = buildDir
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		for _, shell := range []string{"powershell.exe", "pwsh.exe"} {
			t.Run(shell, func(t *testing.T) {
				if _, err := exec.LookPath(shell); err != nil {
					t.Skip(err)
				}
				args := filepath.Join(t.TempDir(), "argv.json")
				cmd := exec.Command(shell, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", `
$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath $env:ROOT_B
$base = (Get-Location).ProviderPath
$cli = Join-Path $base $env:BIN_NAME
$project = Join-Path $base $env:PROJECT_NAME
$opts = @{ InstallDir=$env:BIN_NAME; ReleaseApi='http://127.0.0.1:1/unused' }
$dry = (& $env:INSTALLER @opts -Project $env:PROJECT_NAME -DryRun) -join ' '
if (!$dry.Contains($cli) -or !$dry.Contains($project)) { throw $dry }
if (Test-Path -LiteralPath $env:BOOTSTRAP_FIXTURE_ARGS) { throw 'dry-run started CLI' }
New-PSDrive -Name Fixture -PSProvider FileSystem -Root $base | Out-Null
foreach ($path in @($project, ('Fixture:\' + $env:PROJECT_NAME))) {
 $dry = (& $env:INSTALLER @opts -Project $path -DryRun) -join ' '
 if (!$dry.Contains($project)) { throw $dry }
}
$unc = '\\localhost\share\folder'
$dry = (& $env:INSTALLER @opts -Project $unc -DryRun) -join ' '
if (!$dry.Contains($unc)) { throw $dry }
foreach ($path in @('C:relative','\ambiguous','HKCU:\Software','Env:\TEMP')) {
 $failed=$false
 try { & $env:INSTALLER @opts -Project $path -DryRun } catch { $failed=$true }
 if (!$failed) { throw "accepted $path" }
}
Push-Location HKCU:\
$failed=$false
try { & $env:INSTALLER @opts -DryRun } catch { $failed=$true } finally { Pop-Location }
if (!$failed) { throw 'accepted registry location' }
if (Test-Path -LiteralPath $project) { throw 'dry-run created project' }
$run = & $env:INSTALLER @opts | Where-Object { $_ -like 'Run: *' }
if (!$run) { throw 'missing Run command' }
$copied = & ([scriptblock]::Create($run.Substring(5)))
if ($copied -ne 'onebase fixture start') { throw 'copied command failed' }
& $env:INSTALLER @opts -Project $env:PROJECT_NAME -Agents cursor
`)
				cmd.Dir = a
				cmd.Env = replaceEnv(os.Environ(), map[string]string{"ROOT_B": b, "INSTALLER": script, "BIN_NAME": bin, "PROJECT_NAME": project, "USERPROFILE": root, "BOOTSTRAP_FIXTURE_ARGS": args, "BOOTSTRAP_FIXTURE_WINNER": ""})
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				var got []string
				data, err := os.ReadFile(args)
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(data, &got); err != nil || len(got) != 4 || got[0] != "vibe-init" || filepath.Base(got[1]) != project || !slices.Equal(got[2:], []string{"--agents", "cursor"}) {
					t.Fatalf("argv: %q, %v", got, err)
				}
				// Windows can normalize the case or short name of the runner's temp directory.
				want, err := os.Stat(b)
				if err != nil {
					t.Fatal(err)
				}
				parent, err := os.Stat(filepath.Dir(got[1]))
				if err != nil || !filepath.IsAbs(got[1]) || !os.SameFile(parent, want) {
					t.Fatalf("project directory: %q, %v", got[1], err)
				}
			})
		}
	}
	t.Run("sh", func(t *testing.T) {
		if _, err := exec.LookPath("sh"); err != nil {
			t.Skip(err)
		}
		data, err := os.ReadFile("../../install.sh")
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(b, "install.sh"), []byte(strings.ReplaceAll(string(data), "\r\n", "\n")), 0600)
		write(t, filepath.Join(b, bin, "onebase"), []byte(`#!/bin/sh
case "$1" in
 --version) echo version ;;
 start) echo started ;;
 vibe-init) [ "$2" = --help ] || printf '%s\n' "$@" > argv ;;
 *) exit 1 ;;
esac
`), 0700)
		cmd := exec.Command("sh", "-ec", `
cd ../B
set -- --install-dir "$BIN_NAME" --release-api http://127.0.0.1:1/unused
dry=$(sh install.sh "$@" --project "$PROJECT_NAME" --dry-run)
case "$dry" in *"$PWD/$BIN_NAME/onebase"*"$PWD/$PROJECT_NAME"*) ;; *) exit 2 ;; esac
test ! -e argv && test ! -e "$PROJECT_NAME"
run=$(sh install.sh "$@" | sed -n 's/^Run: //p')
test "$(sh -c "$run")" = started
sh install.sh "$@" --project "$PROJECT_NAME" --agents cursor
printf '%s\n' vibe-init "$PWD/$PROJECT_NAME" --agents cursor > expected
cmp argv expected
`)
		cmd.Dir = a
		cmd.Env = replaceEnv(os.Environ(), map[string]string{"HOME": root, "BIN_NAME": bin, "PROJECT_NAME": project})
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	})
}
