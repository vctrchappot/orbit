"use client";

import React, { useState } from "react";
import type { Device, WorkloadAccount } from "@compute-hub/api-client";
import { Button, FormError } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { errorText } from "@/lib/use-automations";
import { Command } from "@/components/apps/app-ui";

const ALLOW_OWN = "compute-hub-agent workloads setup --allow-own-images";

/** Whether the device can take an app right now, or what to do first. */
export function accountReady(a: WorkloadAccount) {
  return a.set_up && a.allowed && a.online && !a.problem;
}

/** The one step on the device itself. Nobody can do it from here, on purpose. */
export function AccountSetup({ device, account }: { device: Device; account: WorkloadAccount }) {
  const [command, setCommand] = useState("");
  const [own, setOwn] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  if (account.set_up) {
    const [text, fix] = !account.allowed
      ? ["Apps are turned off on this device. To allow them, run this there and restart the Orbit agent:", "compute-hub-agent configure --allow-workloads"]
      : !account.online
        ? [`The app account of ${device.name} is not connected. Is the device on?`, ""]
        : [account.problem ?? "", ""];
    return (
      <div className="space-y-3">
        <p className="text-sm text-foreground">{text}</p>
        {fix && <Command value={fix} />}
      </div>
    );
  }

  const create = async () => {
    setBusy(true);
    setError("");
    try {
      setCommand((await api.startWorkloadSetup(device.id)).command);
    } catch (err) {
      setError(errorText(err, "The command could not be created"));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className="space-y-4">
      <p className="max-w-prose text-sm text-muted-foreground">
        Apps run in an account of their own that cannot log in, cannot read your files and cannot reach your home network. You create it once with a command on {device.name}. It asks for your
        administrator password there. Podman 5 and Tailscale have to be installed.
      </p>
      <label className="flex max-w-prose cursor-pointer items-start gap-2.5 text-sm text-foreground">
        <input type="checkbox" checked={own} onChange={(e) => setOwn(e.target.checked)} className="mt-0.5" />
        <span>
          Allow any app, not only those that come with Orbit
          <span className="block text-muted-foreground">Administrators can then run images from the internet, always inside these limits. You can take this back on the device.</span>
        </span>
      </label>
      {command ? (
        <>
          <Command value={command + (own ? " --allow-own-images" : "")} />
          <p role="status" className="text-sm text-muted-foreground">
            Run this on {device.name} as your normal user. It works once, for 15 minutes. This page continues by itself.
          </p>
        </>
      ) : (
        <Button loading={busy} onClick={() => void create()}>
          Create command
        </Button>
      )}
      <FormError>{error}</FormError>
    </div>
  );
}

export function AllowOwnImages({ device }: { device: Device }) {
  return (
    <div className="space-y-3">
      <p className="max-w-prose text-sm text-foreground">
        {device.name} only runs the apps that come with Orbit. To allow others, run this there. It asks for your administrator password, and this page continues by itself.
      </p>
      <Command value={ALLOW_OWN} />
    </div>
  );
}
