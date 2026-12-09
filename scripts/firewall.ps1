# Legt die einzige Firewall-Regel für winstream an: eingehend TCP, nur aus dem LAN.
# Aufruf (als Administrator): .\scripts\firewall.ps1 [-Port 8443] [-Subnet 192.168.178.0/24]
param(
    [int]$Port = 8443,
    [string]$Subnet = "192.168.178.0/24"
)
$name = "winstream TCP $Port"
Get-NetFirewallRule -DisplayName $name -ErrorAction SilentlyContinue | Remove-NetFirewallRule
New-NetFirewallRule -DisplayName $name -Direction Inbound -Action Allow -Protocol TCP `
    -LocalPort $Port -RemoteAddress $Subnet -Profile Any | Out-Null
Write-Host "Regel '$name' angelegt (nur $Subnet)."
