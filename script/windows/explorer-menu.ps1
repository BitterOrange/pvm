# explorer-menu.ps1: sync or remove the "Create or Open PVM Workspace" Explorer
# context menu entries under HKCU, respecting HKCU\Software\pvm\ExplorerMenu.
param(
    [Parameter(Mandatory)][ValidateSet('install', 'uninstall')][string]$Action,
    [string]$DesktopExe = ''
)
$ErrorActionPreference = 'Stop'

$menuKeys = @(
    'HKCU:\Software\Classes\Directory\shell\pvm.workspace',
    'HKCU:\Software\Classes\Directory\Background\shell\pvm.workspace'
)
$prefsKey = 'HKCU:\Software\pvm'

function Remove-MenuKeys {
    foreach ($k in $menuKeys) {
        if (Test-Path $k) {
            Remove-Item -Path $k -Recurse -Force -ErrorAction Ignore
        }
    }
}

if ($Action -eq 'uninstall') {
    Remove-MenuKeys
    if (Test-Path $prefsKey) {
        Remove-ItemProperty -Path $prefsKey -Name 'ExplorerMenu' -ErrorAction Ignore
        $item = Get-Item -Path $prefsKey -ErrorAction Ignore
        if ($item -and $item.ValueCount -eq 0 -and $item.SubKeyCount -eq 0) {
            Remove-Item -Path $prefsKey -ErrorAction Ignore
        }
    }
    exit 0
}

$pref = (Get-ItemProperty -Path $prefsKey -Name 'ExplorerMenu' -ErrorAction Ignore).ExplorerMenu
if ("$pref" -eq '0') {
    Remove-MenuKeys
    exit 0
}

if ([string]::IsNullOrWhiteSpace($DesktopExe)) {
    throw 'DesktopExe is required for install'
}
$exe = [System.IO.Path]::GetFullPath($DesktopExe)

$uiName = (Get-UICulture).Name
if ($uiName -match '^zh-(CN|SG|Hans)') {
    $label = [regex]::Unescape('\u65b0\u5efa\u6216\u6253\u5f00 PVM \u5de5\u4f5c\u533a')
} elseif ($uiName -match '^zh') {
    $label = [regex]::Unescape('\u65b0\u589e\u6216\u958b\u555f PVM \u5de5\u4f5c\u5340')
} else {
    $label = 'Create or Open PVM Workspace'
}

$indirect = "@`"$exe`",-101"
$muiVerb = $label
try {
    if (-not ('PvmExplorerMenuNative' -as [type])) {
        Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class PvmExplorerMenuNative {
    [DllImport("shlwapi.dll", CharSet = CharSet.Unicode)]
    public static extern int SHLoadIndirectString(string pszSource, StringBuilder pszOutBuf, int cchOutBuf, IntPtr ppvReserved);
}
'@
    }
    $sb = New-Object System.Text.StringBuilder 256
    $hr = [PvmExplorerMenuNative]::SHLoadIndirectString($indirect, $sb, $sb.Capacity, [IntPtr]::Zero)
    if ($hr -eq 0 -and -not [string]::IsNullOrWhiteSpace($sb.ToString())) {
        $muiVerb = $indirect
    }
} catch {
    $muiVerb = $label
}

# %V\. prevents drive roots (e.g. C:\) from escaping the closing quote.
$cmdLine = "`"$exe`" --workspace `"%V\.`""
$icon = "$exe,0"

foreach ($k in $menuKeys) {
    New-Item -Path $k -Force | Out-Null
    Set-ItemProperty -Path $k -Name '(Default)' -Value $label
    Set-ItemProperty -Path $k -Name 'MUIVerb' -Value $muiVerb
    Set-ItemProperty -Path $k -Name 'Icon' -Value $icon
    $ck = "$k\command"
    New-Item -Path $ck -Force | Out-Null
    Set-ItemProperty -Path $ck -Name '(Default)' -Value $cmdLine
}
