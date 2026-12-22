"use client";

import React, { useEffect, useState } from "react";
import { Check, Clock, Copy, KeyRound, Laptop, Monitor, Terminal } from "lucide-react";
import { ApiError, type Device, type WolSupport } from "@compute-hub/api-client";
import { Button, Callout, Field, Input, SegmentedControl, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";

type EnrollPlatform = "macos" | "windows" | "linux";

/** Strip characters that would break out of a quoted shell/PowerShell argument. */
function safeArg(value: string): string {
  return value.replace(/["'`$\\]/g, "").trim();
}

function enrollCommand(platform: EnrollPlatform, server: string, token: string, name: string): { command: string; hint: string } {
  const n = safeArg(name);
  switch (platform) {
    case "windows":
      return {
        command: `powershell -ExecutionPolicy Bypass -File .\\install-agent-windows.ps1 -Server ${server} -Token ${token}${n ? ` -Name "${n}"` : ""}`,
        hint: "Run in a normal (non-admin) PowerShell inside the extracted compute-hub-agent-windows-amd64.zip (make dist-agent). Installs a per-user Scheduled Task. Opt-ins: -AllowPowerActions (sleep/restart/shutdown), -AllowServiceControl (Ollama and Docker containers).",
      };
    case "linux":
      return {
        command: `./install-agent-linux.sh --server ${server} --token ${token}${n ? ` --name "${n}"` : ""}`,
        hint: "Run as your regular user from the extracted Linux bundle or the repo's scripts/ folder. Installs a systemd user service. Opt-ins: --allow-power-actions, --allow-service-control; add --linger to start before login.",
      };
    default:
      return {
        command: `./scripts/install-agent-macos.sh --server ${server} --token ${token}${n ? ` --name "${n}"` : ""}`,
        hint: "Run from the repository on the Mac. Installs a per-user LaunchAgent. Opt-ins: --allow-power-actions (power), --allow-service-control (Ollama and Docker containers).",
      };
  }
}

function platformFor(os?: string): EnrollPlatform {
  return os === "windows" ? "windows" : os === "linux" ? "linux" : "macos";
}

function CopyField({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    } catch {
      /* clipboard needs a secure context; the text stays selectable */
    }
  };
  return (
    <div className="relative rounded-lg border border-border bg-muted/50">
      <pre className="max-h-40 overflow-auto p-3 pr-11 font-mono text-[11.5px] leading-relaxed break-all whitespace-pre-wrap text-foreground select-all">
        {value}
      </pre>
      <Button
        variant="outline"
        size="icon-sm"
        onClick={copy}
        aria-label={copied ? `${label} copied` : `Copy ${label}`}
        className="absolute top-1.5 right-1.5 h-7 w-7"
      >
        {copied ? <Check className="h-3.5 w-3.5 text-success" /> : <Copy className="h-3.5 w-3.5" />}
      </Button>
    </div>
  );
}

export function EnrollDeviceModal({
  open,
  onClose,
  targetDevice,
}: {
  open: boolean;
  onClose: () => void;
  targetDevice?: Device | null;
}) {
  const { toast } = useApp();
  const [label, setLabel] = useState("");
  const [platform, setPlatform] = useState<EnrollPlatform>("macos");
  const [minutes, setMinutes] = useState(15);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [issuedToken, setIssuedToken] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setLabel(targetDevice ? targetDevice.name : "");
    setPlatform(platformFor(targetDevice?.os));
  }, [open, targetDevice]);

  const serverOrigin = typeof window !== "undefined" ? window.location.origin : "http://127.0.0.1:8080";
  const { command, hint } = issuedToken
    ? enrollCommand(platform, serverOrigin, issuedToken, targetDevice ? "" : label)
    : { command: "", hint: "" };

  const resetAndClose = () => {
    setIssuedToken(null);
    setError("");
    onClose();
  };

  const generate = async (e?: React.FormEvent) => {
    e?.preventDefault();
    setBusy(true);
    setError("");
    try {
      const res = await api.createEnrollmentToken({
        label: label.trim() || "Agent enrollment",
        device_id: targetDevice?.id,
        expires_in_minutes: minutes,
      });
      setIssuedToken(res.token);
      toast("Single-use enrollment token created", "success");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to create enrollment token");
    } finally {
      setBusy(false);
    }
  };

  const platformControl = (
    <SegmentedControl
      label="Device platform"
      value={platform}
      onChange={setPlatform}
      size="md"
      className="flex w-full [&>button]:flex-1 [&>button]:justify-center"
      options={[
        { value: "macos", label: <><Laptop className="h-3.5 w-3.5" />macOS</> },
        { value: "windows", label: <><Monitor className="h-3.5 w-3.5" />Windows</> },
        { value: "linux", label: <><Terminal className="h-3.5 w-3.5" />Linux</> },
      ]}
    />
  );

  return (
    <Modal
      open={open}
      onClose={resetAndClose}
      title={targetDevice ? `Enroll agent for ${targetDevice.name}` : "Enroll a device"}
      description={
        issuedToken
          ? "Run this on the device. The token works once and is never shown again."
          : "Creates a single-use, time-limited token that the agent exchanges for its own revocable credential."
      }
      footer={
        issuedToken ? (
          <Button onClick={resetAndClose} className="w-full sm:w-auto">
            Done
          </Button>
        ) : (
          <>
            <Button variant="outline" onClick={resetAndClose} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button onClick={() => generate()} loading={busy} className="w-full sm:w-auto">
              <KeyRound className="h-3.5 w-3.5" />
              Generate token
            </Button>
          </>
        )
      }
    >
      {!issuedToken ? (
        <form onSubmit={generate} className="space-y-4">
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-foreground/90">Platform</p>
            {platformControl}
          </div>
          <Field
            label={targetDevice ? "Token label" : "Device name"}
            htmlFor="enr-label"
            hint={targetDevice ? "The token is bound to this existing device record." : "Used as the token label and as the device's display name."}
          >
            <Input
              id="enr-label"
              data-autofocus
              required
              value={label}
              onChange={(e) => setLabel(e.target.value)}
              placeholder="Windows Desktop (7600X)"
            />
          </Field>
          <Field label="Expires in" htmlFor="enr-ttl">
            <Select id="enr-ttl" value={minutes} onChange={(e) => setMinutes(Number(e.target.value))}>
              <option value={10}>10 minutes</option>
              <option value={15}>15 minutes</option>
              <option value={30}>30 minutes</option>
              <option value={60}>1 hour</option>
              <option value={240}>4 hours</option>
            </Select>
          </Field>
          {error && (
            <p role="alert" className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">
              {error}
            </p>
          )}
          <button type="submit" hidden />
        </form>
      ) : (
        <div className="space-y-4">
          <Callout tone="warning" icon={<Clock />}>
            Shown <strong>once</strong>. Expires in {minutes >= 60 ? `${minutes / 60} h` : `${minutes} min`} and cannot be reused.
          </Callout>
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-foreground/90">Platform</p>
            {platformControl}
          </div>
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-foreground/90">Install command</p>
            <CopyField value={command} label="install command" />
            <p className="text-[11px] leading-relaxed text-muted-foreground">{hint}</p>
          </div>
          <div className="space-y-1.5">
            <p className="text-xs font-medium text-foreground/90">Token only</p>
            <CopyField value={issuedToken} label="enrollment token" />
          </div>
        </div>
      )}
    </Modal>
  );
}

export function DeviceFormModal({
  open,
  onClose,
  device,
  onSaved,
}: {
  open: boolean;
  onClose: () => void;
  device?: Device | null;
  onSaved?: (dev: Device) => void;
}) {
  const { refreshData, toast } = useApp();
  const [name, setName] = useState("");
  const [kind, setKind] = useState<Device["kind"]>("laptop");
  const [os, setOs] = useState("darwin");
  const [cpuModel, setCpuModel] = useState("");
  const [gpuModel, setGpuModel] = useState("");
  const [macAddress, setMacAddress] = useState("");
  const [broadcastAddress, setBroadcastAddress] = useState("");
  const [wolSupported, setWolSupported] = useState<WolSupport>("unknown");
  const [tailscaleIp, setTailscaleIp] = useState("");
  const [lanIp, setLanIp] = useState("");
  const [notes, setNotes] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  // Re-seed the form from the latest device data every time it opens.
  useEffect(() => {
    if (!open) return;
    setName(device?.name ?? "");
    setKind(device?.kind ?? "laptop");
    setOs(device?.os || "darwin");
    setCpuModel(device?.cpu_model ?? "");
    setGpuModel(device?.gpu_model ?? "");
    setMacAddress(device?.mac_address ?? "");
    setBroadcastAddress(device?.broadcast_address ?? "");
    setWolSupported(device?.wol_supported ?? "unknown");
    setTailscaleIp(device?.tailscale_ip ?? "");
    setLanIp(device?.lan_ip ?? "");
    setNotes(device?.notes ?? "");
    setError("");
  }, [open, device]);

  const submit = async (e?: React.FormEvent) => {
    e?.preventDefault();
    if (!name.trim()) {
      setError("Name is required");
      return;
    }
    setBusy(true);
    setError("");
    const payload = {
      name: name.trim(),
      kind,
      os: os.trim(),
      cpu_model: cpuModel.trim(),
      gpu_model: gpuModel.trim(),
      mac_address: macAddress.trim(),
      broadcast_address: broadcastAddress.trim(),
      wol_supported: wolSupported,
      tailscale_ip: tailscaleIp.trim(),
      lan_ip: lanIp.trim(),
      notes: notes.trim(),
    };
    try {
      const res = device ? await api.updateDevice(device.id, payload) : await api.createDevice(payload);
      await refreshData();
      onSaved?.(res.device);
      toast(device ? "Device updated" : "Device registered", "success");
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Failed to save device");
    } finally {
      setBusy(false);
    }
  };

  const legend = "mb-2 text-[11px] font-medium tracking-wide text-subtle-foreground uppercase";

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={device ? "Edit device" : "Register device"}
      description="Hardware and Wake-on-LAN details. Live metrics appear automatically once an agent enrolls."
      className="sm:max-w-xl"
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button onClick={() => submit()} loading={busy} className="w-full sm:w-auto">
            {device ? "Save changes" : "Register device"}
          </Button>
        </>
      }
    >
      <form onSubmit={submit} className="space-y-5">
        <fieldset>
          <legend className={legend}>Identity</legend>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="Name" htmlFor="dev-name" className="sm:col-span-2">
              <Input id="dev-name" data-autofocus required value={name} onChange={(e) => setName(e.target.value)} placeholder="MacBook Pro M4 Pro" />
            </Field>
            <Field label="Type" htmlFor="dev-kind">
              <Select id="dev-kind" value={kind} onChange={(e) => setKind(e.target.value as Device["kind"])}>
                <option value="laptop">Laptop</option>
                <option value="desktop">Desktop</option>
                <option value="server">Server</option>
                <option value="computer">Computer</option>
              </Select>
            </Field>
            <Field label="Operating system" htmlFor="dev-os">
              <Select id="dev-os" value={os} onChange={(e) => setOs(e.target.value)}>
                <option value="darwin">macOS</option>
                <option value="windows">Windows</option>
                <option value="linux">Linux</option>
              </Select>
            </Field>
            <Field label="CPU" htmlFor="dev-cpu">
              <Input id="dev-cpu" value={cpuModel} onChange={(e) => setCpuModel(e.target.value)} placeholder="AMD Ryzen 5 7600X" />
            </Field>
            <Field label="GPU" htmlFor="dev-gpu">
              <Input id="dev-gpu" value={gpuModel} onChange={(e) => setGpuModel(e.target.value)} placeholder="RX 9070 XT" />
            </Field>
          </div>
        </fieldset>

        <fieldset>
          <legend className={legend}>Wake-on-LAN</legend>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="Ethernet MAC address" htmlFor="dev-mac" hint="The wired adapter that receives magic packets.">
              <Input id="dev-mac" value={macAddress} onChange={(e) => setMacAddress(e.target.value)} placeholder="AA:BB:CC:DD:EE:FF" className="font-mono text-[13px]" autoCapitalize="characters" spellCheck={false} />
            </Field>
            <Field label="Broadcast address" htmlFor="dev-bcast" hint="Optional. Defaults to 255.255.255.255.">
              <Input id="dev-bcast" value={broadcastAddress} onChange={(e) => setBroadcastAddress(e.target.value)} placeholder="192.168.1.255" className="font-mono text-[13px]" inputMode="decimal" />
            </Field>
            <Field label="Wake support" htmlFor="dev-wol" className="sm:col-span-2" hint="Mark as verified only after a real wake brought the agent back online.">
              <Select id="dev-wol" value={wolSupported} onChange={(e) => setWolSupported(e.target.value as WolSupport)}>
                <option value="unknown">Unverified</option>
                <option value="supported">Verified (wake tested)</option>
                <option value="limited">Limited / dock-dependent</option>
                <option value="unsupported">Unsupported</option>
              </Select>
            </Field>
          </div>
        </fieldset>

        <fieldset>
          <legend className={legend}>Network & notes</legend>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <Field label="Tailscale IP" htmlFor="dev-ts">
              <Input id="dev-ts" value={tailscaleIp} onChange={(e) => setTailscaleIp(e.target.value)} placeholder="100.x.y.z" className="font-mono text-[13px]" inputMode="decimal" />
            </Field>
            <Field label="LAN IP" htmlFor="dev-lan">
              <Input id="dev-lan" value={lanIp} onChange={(e) => setLanIp(e.target.value)} placeholder="192.168.1.x" className="font-mono text-[13px]" inputMode="decimal" />
            </Field>
            <Field label="Notes" htmlFor="dev-notes" className="sm:col-span-2">
              <Input id="dev-notes" value={notes} onChange={(e) => setNotes(e.target.value)} placeholder="Optional" />
            </Field>
          </div>
        </fieldset>

        {error && (
          <p role="alert" className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">
            {error}
          </p>
        )}
        <button type="submit" hidden />
      </form>
    </Modal>
  );
}
