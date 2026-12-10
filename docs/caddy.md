# Running behind Caddy

Caddy provides a valid certificate, winstream stays on TLS with its self-signed one. winstream handles the sign-in itself, **so set a password first** (`scripts/set-password.ps1`).

## Caddyfile

```
winstream.example.lan {
	reverse_proxy https://192.168.1.10:8443 {
		header_up Host {hostport}
		transport http {
			tls_trust_pool file /etc/caddy/winstream-cert.pem
			tls_server_name localhost
		}
	}
}
```

- **`header_up Host {hostport}` is required.** For HTTPS targets, Caddy 2.11 replaces the `Host` header with the target address. winstream then takes sign-in and WebSocket for requests from a foreign page and rejects them with 403.
- `winstream-cert.pem` is a copy of `data\cert.pem` on the Caddy machine (not `key.pem`). If Caddy runs in Docker, mount the file into the container.
- `tls_server_name localhost` matches the certificate and stays valid if the server gets another IP.
- For names without a public certificate, add `tls internal` and import the Caddy CA in the browser.

## winstream

Enter the address Caddy connects from in `config.yaml`, then restart winstream:

```yaml
trusted_proxies: ["192.168.1.20"]
```

Without this, winstream sees all users under the address of Caddy, and five wrong passwords block everybody together. Never enter the whole LAN, otherwise anybody can forge their address.

To allow access through Caddy only, restrict the firewall rule to its address: `.\scripts\firewall.ps1 -Subnet 192.168.1.20`. Direct access with `https://<IP>:8443` then no longer works.

## Tested

With Caddy 2.11.9 and a test instance (2026-12-10): sign-in, wrong password, client address in the log despite a forged `X-Forwarded-For`, WebSocket with its own origin, rejection of foreign origins (403). **Not** tested: picture and latency through Caddy; that has to be measured in real use.
