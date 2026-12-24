# CI/CD mit GitHub Actions auf eigenen Geräten

Orbit fragt GitHub alle 30 Sekunden nach wartenden Jobs aller verbundenen Repositories, sucht ein Gerät aus, weckt es bei
Bedarf und startet dort einen Runner für genau einen Job in einem Wegwerf-Container. GitHub
muss den Server nie erreichen: Es gibt keinen Webhook und keinen offenen Port.

## Einrichten

### 1. Auf jedem Gerät, das Jobs ausführen soll

Orbit-Agent ab 0.8 und `podman` (empfohlen, rootless) oder `docker`:

```bash
sudo apt install podman                       # Linux, z. B. auf dem VAIO
compute-hub-agent configure --allow-ci        # Grenzen: Standard ist die halbe Maschine
compute-hub-agent configure --ci-cpus 4 --ci-memory 8192 --ci-jobs 1   # optional
```

Danach den Agent neu starten (Linux: `systemctl --user restart compute-hub-agent`,
macOS: `launchctl kickstart -k "gui/$(id -u)/io.computehub.agent"`).

Unter Linux verträgt sich rootless podman nicht mit der Schutzoption `NoNewPrivileges` des
Agent-Dienstes. Der Installer mit `--allow-ci` lässt sie weg. Bei einem bestehenden Agent
einmal von Hand (nur für diesen Dienst; die Jobs im Container behalten die Option):

```bash
mkdir -p ~/.config/systemd/user/compute-hub-agent.service.d
printf '[Service]\nNoNewPrivileges=no\n' > ~/.config/systemd/user/compute-hub-agent.service.d/ci.conf
systemctl --user daemon-reload && systemctl --user restart compute-hub-agent
```

Auch der VAIO braucht dafür einen eigenen Agent, zusätzlich zum Server. Rootless podman
braucht die cgroup-Delegation für `cpu` und `memory`. Fehlt sie, zeigt das Dashboard das als
Problem und startet dort keine Jobs: Ohne Limits läuft nichts.

Fehlen den Jobs Compiler oder `make`, das Image aus `deploy/ci-runner/Dockerfile` bauen und
mit `--ci-image localhost/orbit-runner` wählen.

### 2. GitHub-Token

Ein Token gilt für alle verbundenen Repositories. Unter GitHub → Settings → Developer settings
→ Fine-grained tokens, mit **Only select repositories** und genau den Repositories, die Orbit
bedienen soll:

- **Administration:** Read and write (Runner registrieren und entfernen)
- **Actions:** Read-only (Jobs lesen)

Die Dokumentation von GitHub nennt für die Runner-Registrierung Admin-Zugriff auf das
Repository. Ein Fine-grained Token gilt nur für Repositories eines Besitzers. Ob genau diese zwei Rechte reichen, wurde noch nicht mit einem echten Token
geprüft. Reicht es nicht, steht die Meldung von GitHub oben auf der CI-Seite.

### 3. Im Dashboard

**CI/CD → Connect**, Repositories (höchstens 20) und Token eintragen, mit dem Passwort
bestätigen. Kommt später eines dazu, zuerst den Token bei GitHub dafür freigeben, dann das
Repository unter **Settings** ergänzen. Der gespeicherte Token bleibt, solange mindestens ein
bisheriges Repository verbunden bleibt. Ein entferntes Repository verliert seine laufenden Jobs.

Alle Repositories teilen sich die Geräte, der älteste wartende Job kommt zuerst. Ist eines nicht
erreichbar, steht der Grund auf der CI-Seite und die anderen laufen weiter.

Öffentliche Repositories werden abgelehnt, auch wenn ein verbundenes Repository später öffentlich wird (Prüfung alle 5 Minuten): Sonst könnte jeder per Pull Request Code auf deinen Geräten
ausführen.

### 4. In den Workflows

```yaml
runs-on: [self-hosted, orbit, orbit-m]
```

| Label     | CPU | RAM   | Höchstdauer |
| --------- | --- | ----- | ----------- |
| `orbit-s` | 2   | 3 GB  | 60 min      |
| `orbit-m` | 4   | 8 GB  | 120 min     |
| `orbit-l` | 8   | 16 GB | 360 min     |

Ohne Grössenlabel gilt `orbit-m`. Zusätzlich `x64` oder `arm64` wählt die Architektur.
Jobs laufen immer in Linux-Containern, `windows` und `macos` werden abgelehnt.

Die Workflows dieses Repositories wechseln mit der Repository-Variable
`ORBIT_RUNS_ON = ["self-hosted","orbit","orbit-m"]` auf die eigenen Geräte. Ohne die Variable
bleibt alles auf den Runnern von GitHub.

Bei anderen Repositories geht es genauso: `runs-on: ${{ fromJSON(vars.ORBIT_RUNS_ON || '"ubuntu-latest"') }}`
in den Workflow und die Variable im jeweiligen Repository setzen. GitHub kennt für private
Accounts keine gemeinsamen Variablen.

### Ohne Budget bei GitHub

Jobs auf eigenen Geräten verbrauchen keine GitHub-Minuten. Ohne Budget muss in jedem privaten
Repository `ORBIT_RUNS_ON` gesetzt sein, sonst warten die Jobs auf bezahlte Runner und schlagen
fehl. Orbit startet nur Linux-Container. In diesem Repository gilt deshalb:

- CI und Release laufen ganz auf eigenen Geräten.
- `make publish-release` testet den Agent vor dem Signieren auf dem Mac.
- Für Windows prüft der Release-Workflow nur, ob der Agent kompiliert. Mit Budget startet
  **Actions → CI → Run workflow → all_systems** auch die Tests auf Windows und macOS.

## Wohin ein Job geht

1. Ein freies, eingeschaltetes Gerät, das nicht der Server ist (das stärkste zuerst).
2. Der Server selbst, nur für `orbit-s`, einer auf einmal, und nur wenn neben dem Job noch
   1,5 GB RAM frei sind und die CPU unter 70 % liegt.
3. Sonst wird ein schlafendes Gerät per Wake-on-LAN geweckt.

Kann kein Gerät den Job übernehmen, steht der Grund beim Job. Ein Gerät, das Orbit für CI
geweckt hat, wird nach der eingestellten Ruhezeit wieder schlafen gelegt (dafür braucht es
`--allow-power-actions`). Geräte, die schon liefen, bleiben an.

## Vorrang für die Control Plane

Der Installer gibt den Orbit-Diensten höheres CPU- und I/O-Gewicht. Container auf dem Server
laufen zusätzlich mit niedrigem Gewicht und festen Grenzen. Das Gewicht wirkt zwischen den
Diensten eines Benutzers, also bei rootless podman. Bei Docker mit Root-Daemon greifen nur die
festen Grenzen. Diese Gewichte sind noch nicht auf dem VAIO gemessen.

## Isolation und ihre Grenzen

Jeder Job: neuer Container, keine Ordner des Geräts, kein Runtime-Socket, nicht privilegiert,
ohne Capabilities und ohne `sudo` (ausser mit `--ci-allow-sudo`), harte Grenzen für CPU, RAM
und Prozesse. Der Runner wird bei GitHub nur für diesen einen Job registriert.

Was das **nicht** leistet:

- Container teilen sich den Kernel mit dem Gerät. Das ist keine virtuelle Maschine.
- Container haben Netzwerkzugriff, auch ins LAN und ins Tailnet. Führe nur Code aus, dem du
  so weit vertraust.
- `container:`, `services:` und Docker-Befehle im Job funktionieren nicht, weil es keinen
  Runtime-Socket gibt.
- Der Plattenplatz ist nicht begrenzt.
- Ein Cache zwischen Jobs ist nur der von GitHub (`actions/cache`).

## Ausgaben

Die Ausgabe erscheint live auf der CI-Seite (höchstens 5000 Zeilen, 14 Tage, nur für
`operator` und `admin`). Der Runner gibt Schritt-Ausgaben nicht selbst aus. Orbit liest sie aus
dessen Arbeitsdateien. Sehr kurze Schritte können fehlen, das vollständige Protokoll liegt bei
GitHub.

## Automatisches Deployment

**Settings → Updates → Automatic deployment** (standardmässig aus). Orbit installiert dann alle
30 Minuten neuere, mit deinem Schlüssel signierte Releases samt Agent-Updates. Während
CI-Jobs läuft nichts. Schlägt der Health-Check fehl, stellt der Updater die vorige Version und
die Datenbank wieder her, und diese Version wird nicht erneut versucht. Unsignierte Entwürfe
aus der Release-Pipeline werden nie installiert.
