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
$muiCacheRoot = 'HKCU:\Software\Classes\Local Settings\MuiCache'
$stringId = 102

function Remove-MenuKeys {
    foreach ($k in $menuKeys) {
        if (Test-Path $k) {
            Remove-Item -Path $k -Recurse -Force -ErrorAction Ignore
        }
    }
}

function Clear-MenuMuiCache {
    param([string]$ExePath = '')
    if (-not (Test-Path $muiCacheRoot)) {
        return
    }
    $prefix = ''
    if (-not [string]::IsNullOrWhiteSpace($ExePath)) {
        $prefix = "@`"$ExePath`",-".ToLowerInvariant()
    }
    $keys = @($muiCacheRoot)
    $subKeys = Get-ChildItem -Path $muiCacheRoot -Recurse -ErrorAction Ignore
    if ($subKeys) {
        foreach ($sk in $subKeys) {
            $keys += $sk.PSPath
        }
    }
    foreach ($keyPath in $keys) {
        $item = Get-Item -Path $keyPath -ErrorAction Ignore
        if (-not $item) {
            continue
        }
        foreach ($name in $item.GetValueNames()) {
            $lower = $name.ToLowerInvariant()
            $match = $false
            if ($prefix -ne '') {
                $match = $lower.StartsWith($prefix)
            } else {
                $match = $lower -like '*\pvm-desktop.exe",-10*'
            }
            if ($match) {
                Remove-ItemProperty -Path $keyPath -Name $name -ErrorAction Ignore
            }
        }
    }
}

if ($Action -eq 'uninstall') {
    Remove-MenuKeys
    Clear-MenuMuiCache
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

if (-not ('PvmExplorerMenuNative' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class PvmExplorerMenuNative {
    [DllImport("kernel32.dll")]
    public static extern ushort GetUserDefaultUILanguage();
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern IntPtr LoadLibraryExW(string lpLibFileName, IntPtr hFile, uint dwFlags);
    [DllImport("kernel32.dll")]
    public static extern bool FreeLibrary(IntPtr hLibModule);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern int LoadStringW(IntPtr hInstance, uint uID, StringBuilder lpBuffer, int cchBufferMax);
}
'@
}

$langId = [PvmExplorerMenuNative]::GetUserDefaultUILanguage()
if (($langId -band 0x03ff) -eq 0x04) {
    $sub = $langId -shr 10
    if ($sub -eq 0x02 -or $sub -eq 0x04) {
        $label = [regex]::Unescape('\u65b0\u5efa\u6216\u6253\u5f00 PVM \u5de5\u4f5c\u533a')
    } else {
        $label = [regex]::Unescape('\u65b0\u589e\u6216\u958b\u555f PVM \u5de5\u4f5c\u5340')
    }
} else {
    $label = 'Create or Open PVM Workspace'
}

# Check resource presence with LoadLibraryExW + LoadStringW instead of
# SHLoadIndirectString so this script does not write to MuiCache.
$muiVerb = $label
try {
    $h = [PvmExplorerMenuNative]::LoadLibraryExW($exe, [IntPtr]::Zero, 0x22)
    if ($h -ne [IntPtr]::Zero) {
        try {
            $sb = New-Object System.Text.StringBuilder 256
            $n = [PvmExplorerMenuNative]::LoadStringW($h, [uint32]$stringId, $sb, $sb.Capacity)
            if ($n -gt 0) {
                $muiVerb = "@`"$exe`",-$stringId"
            }
        } finally {
            [void][PvmExplorerMenuNative]::FreeLibrary($h)
        }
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
Clear-MenuMuiCache -ExePath $exe
