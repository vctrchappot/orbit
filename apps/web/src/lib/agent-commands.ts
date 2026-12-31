/** Commands the user copies to a device: installing the agent and switching features on. */
export type AgentPlatform = "macos" | "windows" | "linux";

export function platformFor(os?: string): AgentPlatform {
  return os === "windows" ? "windows" : os === "linux" ? "linux" : "macos";
}

/** Strip characters that would break out of a quoted shell/PowerShell argument. */
function safeArg(value: string): string {
  return value.replace(/["'`$\\]/g, "").trim();
}

export interface EnrollOptions {
  platform: AgentPlatform;
  server: string;
  token: string;
  name: string;
  fullAccess: boolean;
  /** "os-arch" pairs the server has an agent for. */
  published: string[];
}

export function enrollCommand({ platform, server, token, name, fullAccess, published }: EnrollOptions): { command: string; hint: string } {
  const n = safeArg(name);
  const os = platform === "macos" ? "darwin" : platform;
  const download = published.some((p) => p.startsWith(`${os}-`));
  if (platform === "windows") {
    const args = `-Server ${server} -Token ${token}${n ? ` -Name "${n}"` : ""}${fullAccess ? " -FullAccess" : ""}`;
    return download
      ? {
          command: `$f="$env:TEMP\\orbit-install.ps1"; iwr -UseBasicParsing ${server}/api/v1/agent/install/windows -OutFile $f; powershell -ExecutionPolicy Bypass -File $f ${args}`,
          hint: "Paste into a normal (non-admin) PowerShell on the device. Nothing to download or copy first.",
        }
      : {
          command: `powershell -ExecutionPolicy Bypass -File .\\install-agent-windows.ps1 ${args}`,
          hint: "This server has no published Windows agent. Run it in the extracted bundle from make dist-agent.",
        };
  }
  const args = `--server ${server} --token ${token}${n ? ` --name "${n}"` : ""}${fullAccess ? " --full-access" : ""}`;
  return download
    ? {
        command: `curl -fsSL ${server}/api/v1/agent/install/${platform} | bash -s -- ${args}`,
        hint: `Paste into a terminal on the device, as your normal user (no sudo).${platform === "macos" ? " It opens the Screen Sharing setting if that is still off." : ""}`,
      }
    : {
        command: `./scripts/install-agent-${platform}.sh ${args}`,
        hint: "This server has no published agent for this system. Run it from a copy of the repository.",
      };
}

/** One command that changes agent settings on a device and restarts the agent. */
export function configureCommand(platform: AgentPlatform, features: { terminal?: boolean; tunnels?: boolean; files?: boolean; sshKeys?: boolean; unlock?: boolean }): string {
  const flags = [features.terminal && "--allow-terminal", features.tunnels && "--allow-tunnels", features.sshKeys && "--allow-ssh-keys", features.unlock && "--allow-unlock"].filter(Boolean);
  if (platform === "windows") {
    if (features.files) flags.push(`--file-roots "$env:USERPROFILE\\Orbit" --allow-file-write`);
    const make = features.files ? `mkdir -Force "$env:USERPROFILE\\Orbit" | Out-Null; ` : "";
    return `${make}& "$env:LOCALAPPDATA\\ComputeHub\\bin\\compute-hub-agent.exe" configure ${flags.join(" ")}; Stop-ScheduledTask 'Compute Hub Agent'; Start-ScheduledTask 'Compute Hub Agent'`;
  }
  if (features.files) flags.push(`--file-roots "$HOME/Orbit" --allow-file-write`);
  const make = features.files ? `mkdir -p "$HOME/Orbit" && ` : "";
  const restart = platform === "macos" ? "launchctl kickstart -k gui/$(id -u)/io.computehub.agent" : "systemctl --user restart compute-hub-agent";
  return `${make}~/.local/bin/compute-hub-agent configure ${flags.join(" ")} && ${restart}`;
}

function agentProgram(platform: AgentPlatform): string {
  return platform === "windows" ? `& "$env:LOCALAPPDATA\\ComputeHub\\bin\\compute-hub-agent.exe"` : "~/.local/bin/compute-hub-agent";
}

/** Installs, changes or removes the optional privileged helper. The person at the device grants the rights. */
export function helperCommand(platform: AgentPlatform, what: "setup" | "remove", allow: string[] = []): string {
  return [agentProgram(platform), "helper", what, allow.length === 1 && `--allow ${allow[0]}`].filter(Boolean).join(" ");
}

/** Applies one prepared change by hand (Linux and macOS). */
export function applyCommand(platform: AgentPlatform, changeId: string): string {
  return `${agentProgram(platform)} security apply ${changeId}`;
}

/** Runs the installed helper itself, which needs administrator rights. */
export function helperLocalCommand(platform: AgentPlatform, args: string): string {
  if (platform === "windows") return `& "C:\\Program Files\\OrbitHelper\\orbit-helper.exe" ${args}`;
  return `sudo ${platform === "macos" ? "/Library/PrivilegedHelperTools" : "/usr/local/libexec"}/orbit-helper ${args}`;
}

/** What the user has to switch on for the screen view; Orbit cannot do it for them. */
export function screenSharingHelp(platform: AgentPlatform): string {
  switch (platform) {
    case "macos":
      return "On the Mac, turn on System Settings → General → Sharing → Screen Sharing. macOS only lets a person flip this switch.";
    case "windows":
      return "Windows has no VNC server built in. Install one (for example TightVNC), or open a tunnel to port 3389 and use Remote Desktop.";
    default:
      return "Turn on screen sharing (VNC, port 5900) in this computer's desktop settings.";
  }
}
