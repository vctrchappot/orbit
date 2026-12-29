"use client";

import React, { useState } from "react";
import { Share2 } from "lucide-react";
import type { Device, Workload, WorkloadAccess, WorkloadAccount, WorkloadReach } from "@compute-hub/api-client";
import { Button, CopyButton, DataRow, Field, FormError } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { Command, address } from "@/components/apps/app-ui";
import { Modal } from "@/components/modal";
import { PasswordInput } from "@/components/secret-fields";

const FUNNEL_PORTS = [8443, 10000];
const ORDER: WorkloadReach[] = ["tailnet", "home", "public"];
const NAMES: Record<WorkloadReach, string> = { tailnet: "Only my devices on Tailscale", home: "Also my home network", public: "Everybody" };
const label = (a: WorkloadAccess) => (a.protocol === "udp" && !/udp/i.test(a.name) ? `${a.name} (UDP)` : a.name);

function Address({ value, name }: { value: string; name: string }) {
  return (
    <span className="flex min-w-0 items-center justify-end gap-1">
      <span className="min-w-0 break-all">{value}</span>
      <CopyButton value={value} label={`Copy address of ${name}`} />
    </span>
  );
}

function explain(reach: WorkloadReach, a: WorkloadAccess): string {
  if (reach === "tailnet") return "Nobody else can see it.";
  if (reach === "home") return a.web ? "Every device in the same network can open it, without encryption (http)." : "Every device in the same network can use it.";
  return a.web
    ? "The whole internet can open it over Tailscale Funnel, which has to be allowed in your tailnet."
    : "It answers to every address. For the internet, your router also has to forward the port; Orbit does not change your router or firewall and cannot see whether it works.";
}

/** The addresses of an app, and who may use each of them. */
export function Ways({ device, account, app, admin }: { device: Device; account: WorkloadAccount; app: Workload; admin: boolean }) {
  const { toast } = useApp();
  const [way, setWay] = useState<WorkloadAccess | null>(null);
  const [reach, setReach] = useState<WorkloadReach>("tailnet");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const wider = !!way && ORDER.indexOf(reach) > 0;
  const allowed = (r: WorkloadReach) => ORDER.indexOf(r) <= ORDER.indexOf(account.reach);
  const funnel = !!way?.web && reach === "public" && !FUNNEL_PORTS.includes(way.port);

  const start = (a: WorkloadAccess) => {
    setWay(a);
    setReach(a.reach);
    setPassword("");
    setError("");
  };
  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!way) return;
    setBusy(true);
    setError("");
    try {
      const { workload } = await api.setWorkloadReach(device.id, app.id, { port: way.port, protocol: way.protocol, reach, password });
      const now = workload.access.find((a) => a.port === way.port && a.protocol === way.protocol);
      if (now?.outside_message) toast(now.outside_message, "error");
      setWay(null);
    } catch (err) {
      setError(errorText(err, "It could not be changed"));
    } finally {
      setBusy(false);
      setPassword("");
    }
  };

  return (
    <>
      {app.access.map((a) => (
        <DataRow key={`${a.port}/${a.protocol}`} label={label(a)}>
          <div className="min-w-0">
            <Address value={address(a)} name={a.name} />
            {a.open_outside &&
              (a.home_addresses ?? []).map((ip) => <Address key={ip} value={a.web ? `http://${ip}:${a.port}` : `${ip}:${a.port}`} name={`${a.name} in the home network`} />)}
            {!a.open && a.message && app.wanted === "running" && <span className="block text-warning">{a.message}</span>}
            {a.reach !== "tailnet" && (
              <span className="block text-warning">
                {a.reach === "public" ? "Open to everybody" : "Open to the home network"}
                {!a.open_outside && (app.wanted === "running" ? ", but not right now" : " while the app runs")}
              </span>
            )}
            {a.outside_message && app.wanted === "running" && <span className="block max-w-prose text-warning">{a.outside_message}</span>}
            {a.reach === "public" && a.open_outside && !a.web && (
              <span className="block max-w-prose font-normal text-muted-foreground">
                For the internet, forward {a.protocol.toUpperCase()} {a.port} on your router to {a.home_addresses?.[0] ?? "this device"}.
              </span>
            )}
            {admin && (
              <Button variant="ghost" size="xs" className="-mr-2.5" aria-label={`Who can use ${label(a)}`} onClick={() => start(a)}>
                <Share2 className="h-3.5 w-3.5" /> Who can use it
              </Button>
            )}
          </div>
        </DataRow>
      ))}

      <Modal
        open={way !== null}
        onClose={() => setWay(null)}
        title={way ? `Who can use ${label(way)}?` : ""}
        className="sm:max-w-lg"
        footer={
          <>
            <Button variant="outline" onClick={() => setWay(null)} disabled={busy} className="w-full sm:w-auto">
              Cancel
            </Button>
            <Button type="submit" form="app-reach" loading={busy} disabled={!way || reach === way.reach || !allowed(reach) || funnel} className="w-full sm:w-auto">
              {wider ? "Open" : "Save"}
            </Button>
          </>
        }
      >
        {way && (
          <form id="app-reach" onSubmit={save} className="space-y-4">
            <fieldset className="space-y-3">
              <legend className="sr-only">Who can use it</legend>
              {ORDER.map((r) => (
                <label key={r} className="flex cursor-pointer items-start gap-2.5 text-sm text-foreground">
                  <input type="radio" name="reach" className="mt-0.5" checked={reach === r} onChange={() => setReach(r)} />
                  <span>
                    {NAMES[r]}
                    <span className="block text-muted-foreground">{explain(r, way)}</span>
                  </span>
                </label>
              ))}
            </fieldset>
            {!allowed(reach) ? (
              <div className="space-y-2">
                <p className="text-sm text-foreground">{device.name} does not allow that yet. Only its owner can, on the device itself. Then restart the agent:</p>
                <Command value={`compute-hub-agent configure --workload-reach ${reach}`} />
              </div>
            ) : funnel ? (
              <p className="text-sm text-warning">Tailscale opens web pages to the internet on port 8443 or 10000 only. Change the port under Change first.</p>
            ) : (
              wider && (
                <>
                  <p className="text-sm text-foreground">
                    Only open apps with a login or an allowlist of their own, and keep them up to date. Orbit does not check who connects and does not protect against overload. The app sees all visitors under one address.
                  </p>
                  {reach !== way.reach && (
                    <Field label="Your Orbit password" htmlFor="reach-password">
                      <PasswordInput id="reach-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
                    </Field>
                  )}
                </>
              )
            )}
            <FormError>{error}</FormError>
          </form>
        )}
      </Modal>
    </>
  );
}
