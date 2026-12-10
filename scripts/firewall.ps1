# Legt die einzige Firewall-Regel für winstream an: eingehend TCP, nur aus dem LAN.
# Aufruf (als Administrator): .\scripts\firewall.ps1 [-Port 8443] [-Subnet 192.168.178.0/24] [-Remove]
# Ohne -Subnet gilt das Netz der Schnittstelle mit der Standardroute.
param(
    [int]$Port = 8443,
    [string]$Subnet,
    [switch]$Remove
)
$ErrorActionPreference = "Stop"
$name = "winstream TCP $Port"
if ($Remove) {
    Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    Write-Host "Regel '$name' entfernt."
    return
}
if (-not $Subnet) {
    $route = Get-NetRoute -DestinationPrefix "0.0.0.0/0" | Sort-Object { $_.RouteMetric + $_.InterfaceMetric } | Select-Object -First 1
    $ip = Get-NetIPAddress -InterfaceIndex $route.InterfaceIndex -AddressFamily IPv4 | Select-Object -First 1
    $bytes = $ip.IPAddress.Split(".") | ForEach-Object { [int]$_ }
    $net = for ($i = 0; $i -lt 4; $i++) {
        $bits = [Math]::Max(0, [Math]::Min(8, $ip.PrefixLength - 8 * $i))
        $bytes[$i] -band (256 - [Math]::Pow(2, 8 - $bits))
    }
    $Subnet = "$($net -join '.')/$($ip.PrefixLength)"
}
Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName $name -Direction Inbound -Action Allow -Protocol TCP `
    -LocalPort $Port -RemoteAddress $Subnet -Profile Any | Out-Null
Write-Host "Regel '$name' angelegt (nur $Subnet)."
