# Orbit auf dem VIVO installieren (Linux)

Voraussetzung: x86_64-Linux mit systemd, per Ethernet am Router, Node.js 18.18 oder neuer
(Ubuntu 24.04 oder Debian 12 reichen; Ubuntu 22.04 liefert ein zu altes Node).

## 1. Einmal im Tailscale-Admin (login.tailscale.com)

- DNS: **MagicDNS** und **HTTPS Certificates** einschalten.
- Nach Schritt 2 unter Machines beim VIVO **Disable key expiry** wählen, sonst fällt er
  nach Ablauf des Schlüssels aus dem Netz.

## 2. Auf dem VIVO

```bash
sudo apt update && sudo apt install -y nodejs sqlite3 curl
curl -fsSL https://tailscale.com/install.sh | sh
sudo tailscale up
sudo tailscale set --operator=$USER
```

## 3. Auf dem Mac: Paket bauen und übertragen

```bash
make dist-server
tailscale file cp bin/orbit-server-linux-amd64.tar.gz <vivo-name>:
```

Ist `tailscale` nicht im Pfad: `/Applications/Tailscale.app/Contents/MacOS/Tailscale`.
Alternativ geht `scp` oder ein USB-Stick.

`make dist-server` legt beim ersten Mal den Signierschlüssel für Agent-Updates an:
`~/.config/compute-hub/release.key`. **Sichere ihn** und kopiere ihn nie auf den Server.

## 4. Auf dem VIVO: installieren

```bash
mkdir -p ~/orbit-install
tailscale file get ~/orbit-install
tar -xzf ~/orbit-install/orbit-server-linux-amd64.tar.gz -C ~/orbit-install
~/orbit-install/orbit-server/install.sh
```

Am Ende stehen die Adresse (`https://<vivo>.<tailnet>.ts.net`) und das Setup-Token da.
Adresse öffnen und Admin-Konto anlegen.

Meldet der Installer, dass der Laptop bei zugeklapptem Deckel schlafen würde, führe die
angezeigten Befehle aus und schalte den automatischen Ruhezustand ab.

## 5. Geräte verbinden

In Orbit: **Devices → Enroll Device**, Token erzeugen.

Mac:

```bash
./scripts/install-agent-macos.sh --server https://<vivo>.<tailnet>.ts.net \
  --token <TOKEN> --update-key "$(cat ~/.config/compute-hub/release.key.pub)"
```

Windows und Linux: `make dist-agent`, dann wie in
[agent-windows-linux.md](agent-windows-linux.md). Den Update-Schlüssel ebenfalls mitgeben
(`-UpdateKey` bzw. `--update-key`).

## Von unterwegs

Tailscale auf dem iPhone oder Laptop installieren, mit demselben Konto anmelden, die
Adresse öffnen. Auf dem iPhone: **Teilen → Zum Home-Bildschirm**. Portfreigaben am Router,
`tailscale funnel` oder ein öffentlicher Tunnel sind nicht nötig und nicht vorgesehen.

## Später

| Aufgabe | Befehl auf dem VIVO |
| --- | --- |
| Update | Schritte 3 und 4 wiederholen; Daten und Einstellungen bleiben |
| Status | `systemctl --user status 'orbit-*'` |
| Log | `tail -f ~/.local/share/orbit/data/core.log` |
| Neustart | `systemctl --user restart orbit-core orbit-web orbit-gateway` |
| Entfernen | `~/orbit-install/orbit-server/install.sh --uninstall` |

### Backup und Wiederherstellung

Täglich eine Kopie in `~/.local/share/orbit/data/backups`, die letzten 14 bleiben. Sie
liegt auf derselben Festplatte: Kopiere ab und zu eine auf ein anderes Gerät.

Wiederherstellen (`DATUM` ersetzen; der alte Stand wird umbenannt, nicht gelöscht):

```bash
systemctl --user stop orbit-core
cd ~/.local/share/orbit/data
mkdir -p before-restore && mv compute-hub.db* before-restore/
cp backups/orbit-DATUM.db compute-hub.db
systemctl --user start orbit-core
```
