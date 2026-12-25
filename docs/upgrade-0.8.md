# Umstieg auf Orbit 0.8

Gilt für eine bestehende Installation (Server auf dem VIVO, Agent auf dem Mac). Geräte,
Konten, Verlauf und Einstellungen bleiben erhalten. Niemand muss neu eingeschrieben werden.

## Was sich an den Daten ändert

Beim ersten Start wendet der Server die Migrationen `0006` bis `0010` an. Sie ergänzen nur
Spalten und Tabellen. Ein älterer Server soll diese Datenbank trotzdem nicht öffnen: Der Weg
zurück führt über die Sicherung aus Schritt 1.

## 1. Auf dem VIVO: sichern

```bash
systemctl --user stop orbit-core
mkdir -p ~/orbit-before-0.8
cp -p ~/.local/share/orbit/data/compute-hub.db* ~/orbit-before-0.8/
cp -p ~/.config/orbit/orbit.env ~/orbit-before-0.8/
systemctl --user start orbit-core
```

## 2. Auf dem Mac: Paket bauen und übertragen

```bash
make dist-server
tailscale file cp bin/orbit-server-linux-amd64.tar.gz <vivo-name>:
```

## 3. Auf dem VIVO: einmal von Hand installieren

```bash
mkdir -p ~/orbit-0.8
tailscale file get ~/orbit-0.8
tar -xzf ~/orbit-0.8/orbit-server-linux-amd64.tar.gz -C ~/orbit-0.8
~/orbit-0.8/orbit-server/install.sh
```

Der Installer verschiebt die alte Programmversion nach
`~/.local/share/orbit/versions/before-updates-<Zeit>` und richtet den Updater ein. Danach
laufen Updates über **Settings → Updates and backup** im Dashboard.

## 4. Agent auf dem Mac erneuern

Der vorhandene Agent behält Identität und Token. Nur das Programm wird ersetzt:

```bash
cd <Projektordner>
(cd services/agent && go build -o ~/.local/bin/compute-hub-agent ./cmd/agent)
~/.local/bin/compute-hub-agent configure \
  --update-key "$(cat ~/.config/compute-hub/release.key.pub)" --allow-self-update
launchctl kickstart -k "gui/$(id -u)/io.computehub.agent"
```

Die neuen Funktionen sind aus, bis du sie auf dem Gerät erlaubst. Nur was du willst:

```bash
~/.local/bin/compute-hub-agent configure --allow-terminal      # Terminal im Browser
~/.local/bin/compute-hub-agent configure --allow-tunnels       # Ports, VNC, RDP
~/.local/bin/compute-hub-agent configure --allow-service-control  # Apps und Dienste starten
~/.local/bin/compute-hub-agent configure --allow-power-actions    # Schlafen, Neustart
~/.local/bin/compute-hub-agent app add --name "T3 Code" --path "/Applications/<App>.app/Contents/MacOS/<Programm>"
launchctl kickstart -k "gui/$(id -u)/io.computehub.agent"
```

Windows und Linux: neues Paket mit `make dist-agent` bauen und den Installer erneut ausführen
wie in [agent-windows-linux.md](agent-windows-linux.md), oder das Update aus dem Dashboard
anstossen, sobald `--allow-self-update` gesetzt ist.

Für CI/CD auf eigenen Geräten danach [ci.md](ci.md) folgen.

## 5. Prüfen

- Dashboard öffnen, alle Geräte sind da und das laufende ist online.
- **Settings → Updates and backup** zeigt Version 0.8.0.
- Geräteseite → Wake-Diagnose ansehen.
- Unter **Settings → Updates and backup** ein Backup herunterladen.

## Zurück zur alten Version

```bash
systemctl --user stop orbit-core orbit-web orbit-gateway
cd ~/.local/share/orbit
mkdir -p data/failed-0.8 && mv data/compute-hub.db* data/failed-0.8/
cp -p ~/orbit-before-0.8/compute-hub.db* data/
```

Danach das alte Paket erneut mit seinem `install.sh` installieren. Hast du es nicht mehr,
baue es aus dem Git-Stand, der vorher lief (`git checkout <commit> && make dist-server`).
