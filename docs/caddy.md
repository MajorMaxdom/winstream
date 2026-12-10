# Betrieb hinter Caddy

Caddy liefert ein gültiges Zertifikat, winstream bleibt bei TLS mit seinem selbstsignierten Zertifikat. Die Anmeldung macht winstream selbst, **deshalb vorher ein Passwort setzen** (`scripts/set-password.ps1`).

## Caddyfile

```
winstream.example.lan {
	reverse_proxy https://192.168.178.169:8443 {
		header_up Host {hostport}
		transport http {
			tls_trust_pool file /etc/caddy/winstream-cert.pem
			tls_server_name localhost
		}
	}
}
```

- **`header_up Host {hostport}` ist nötig.** Caddy 2.11 ersetzt bei HTTPS-Zielen den `Host`-Header durch die Zieladresse. winstream hält Anmeldung und WebSocket dann für Anfragen einer fremden Seite und lehnt sie mit 403 ab.
- `winstream-cert.pem` ist eine Kopie von `data\cert.pem` auf dem Caddy-Rechner (nicht `key.pem`). Läuft Caddy in Docker, muss die Datei in den Container eingebunden sein.
- `tls_server_name localhost` passt zum Zertifikat und bleibt gültig, wenn die VM eine andere IP bekommt.
- Für Namen ohne öffentliches Zertifikat `tls internal` ergänzen und die Caddy-CA im Browser importieren.

## winstream

In `config.yaml` die Adresse eintragen, von der Caddy kommt, dann winstream neu starten:

```yaml
trusted_proxies: ["192.168.178.119"]
```

Ohne diesen Eintrag sieht winstream alle Nutzer unter der Adresse von Caddy. Fünf Fehlversuche sperren dann alle gemeinsam. Nie das ganze LAN eintragen, sonst kann jeder seine Adresse fälschen.

Soll der Zugriff nur noch über Caddy möglich sein, die Firewall-Regel auf dessen Adresse einschränken: `.\scripts\firewall.ps1 -Subnet 192.168.178.119`. Der direkte Zugriff über `https://<IP>:8443` geht dann nicht mehr.

## Geprüft

Mit Caddy 2.11.9 und einer Testinstanz (10.12.2026): Anmeldung, falsches Passwort, Client-Adresse im Log trotz gefälschtem `X-Forwarded-For`, WebSocket mit eigenem Origin, Ablehnung fremder Origins (403). **Nicht** geprüft: Bildübertragung und Latenz über Caddy, gemessen werden muss das im echten Betrieb.
