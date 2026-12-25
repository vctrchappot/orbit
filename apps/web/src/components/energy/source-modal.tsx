"use client";

import React, { useState } from "react";
import type { Device, EnergyMeterInput, EnergySettings, MeterKind } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Select } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { METER_LABEL, formatWatts, typedNumber } from "@/lib/energy";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";
import { SecretInput } from "@/components/secret-fields";

/** A smart plug, an estimate, both or neither for one device. */
export function SourceModal({ device, settings, onClose, onSaved }: { device: Device; settings: EnergySettings; onClose: () => void; onSaved: () => void }) {
  const { toast } = useApp();
  const [kind, setKind] = useState<MeterKind | "">(settings.meter?.kind ?? "");
  const [address, setAddress] = useState(settings.meter?.address.replace(/^http:\/\//, "") ?? "");
  const [entity, setEntity] = useState(settings.meter?.entity ?? "");
  const [token, setToken] = useState("");
  const [idle, setIdle] = useState(settings.idle_watts?.toString() ?? "");
  const [full, setFull] = useState(settings.max_watts?.toString() ?? "");
  const [tested, setTested] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<"test" | "save" | null>(null);

  const meter = (): EnergyMeterInput | null =>
    kind ? { kind, address: address.trim(), entity: entity.trim(), ...(kind === "homeassistant" && token.trim() ? { token: token.trim() } : {}) } : null;
  const change = <T,>(set: (v: T) => void) => (v: T) => {
    set(v);
    setTested("");
    setError("");
  };

  const test = async () => {
    const m = meter();
    if (!m) return;
    setBusy("test");
    setError("");
    setTested("");
    try {
      setTested(`It answers: ${formatWatts((await api.testMeter(device.id, m)).watts)} right now.`);
    } catch (err) {
      setError(errorText(err, "The plug could not be asked"));
    } finally {
      setBusy(null);
    }
  };

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    const idle_watts = typedNumber(idle);
    const max_watts = typedNumber(full);
    const none = !idle.trim() && !full.trim();
    if (!none && (idle_watts === null || max_watts === null || idle_watts <= 0 || max_watts < idle_watts)) {
      return setError("The estimate needs two numbers in watts, and the one under full load is the higher one.");
    }
    setBusy("save");
    setError("");
    try {
      await api.setDeviceEnergy(device.id, { idle_watts, max_watts, meter: meter() });
      toast("Saved", "success");
      onSaved();
    } catch (err) {
      setError(errorText(err, "The settings could not be saved"));
      setBusy(null);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title={`Power of ${device.name}`}
      description="A smart plug measures everything at the socket and always goes first. After it comes the sensor of the device, then the estimate."
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="energy-source" loading={busy === "save"} disabled={busy === "test"} className="w-full sm:w-auto">
            Save
          </Button>
        </>
      }
    >
      <form id="energy-source" onSubmit={save} className="space-y-6">
        <fieldset className="space-y-4">
          <legend className="text-sm font-semibold text-foreground">Smart plug</legend>
          <Field label="Kind" htmlFor="meter-kind">
            <Select id="meter-kind" value={kind} onChange={(e) => change(setKind)(e.target.value as MeterKind | "")}>
              <option value="">None</option>
              {Object.entries(METER_LABEL).map(([k, name]) => (
                <option key={k} value={k}>
                  {name}
                </option>
              ))}
            </Select>
          </Field>
          {kind && (
            <>
              <Field label="Address" htmlFor="meter-address" hint="Orbit's server asks it directly, so both must be in the same home network or tailnet.">
                <Input
                  id="meter-address"
                  required
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  value={address}
                  onChange={(e) => change(setAddress)(e.target.value)}
                  placeholder={kind === "homeassistant" ? "192.168.1.20:8123" : "192.168.1.40"}
                />
              </Field>
              {kind === "shelly" && (
                <Field label="Channel" htmlFor="meter-channel" hint="Leave 0 for a plug with one socket.">
                  <Input id="meter-channel" inputMode="numeric" value={entity} onChange={(e) => change(setEntity)(e.target.value)} placeholder="0" />
                </Field>
              )}
              {kind === "homeassistant" && (
                <>
                  <Field label="Sensor" htmlFor="meter-entity" hint="The entity that shows the power in W or kW.">
                    <Input
                      id="meter-entity"
                      required
                      autoCapitalize="none"
                      autoCorrect="off"
                      spellCheck={false}
                      value={entity}
                      onChange={(e) => change(setEntity)(e.target.value)}
                      placeholder="sensor.desk_power"
                    />
                  </Field>
                  <Field
                    label="Access token"
                    htmlFor="meter-token"
                    hint="A long-lived token from your Home Assistant profile. It stays on Orbit's server and is never shown again."
                  >
                    <SecretInput
                      id="meter-token"
                      value={token}
                      onChange={(e) => change(setToken)(e.target.value)}
                      placeholder={settings.meter?.has_token ? "Saved. Fill in only to replace it." : ""}
                    />
                  </Field>
                </>
              )}
              <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
                <Button variant="secondary" loading={busy === "test"} disabled={busy === "save" || !address.trim()} onClick={() => void test()}>
                  Test
                </Button>
                <span role="status" className="text-sm text-foreground">
                  {tested}
                </span>
              </div>
            </>
          )}
        </fieldset>
        <fieldset className="space-y-3">
          <legend className="text-sm font-semibold text-foreground">Estimate</legend>
          <p className="text-sm text-muted-foreground">
            For devices that cannot measure themselves. Read both values once from a power meter or the data sheet. The result is always marked as estimated and follows the processor only, not the graphics card.
          </p>
          <div className="grid grid-cols-2 gap-3">
            <Field label="Watts when idle" htmlFor="est-idle">
              <Input id="est-idle" inputMode="decimal" value={idle} onChange={(e) => change(setIdle)(e.target.value)} placeholder="45" />
            </Field>
            <Field label="Watts under full load" htmlFor="est-full">
              <Input id="est-full" inputMode="decimal" value={full} onChange={(e) => change(setFull)(e.target.value)} placeholder="250" />
            </Field>
          </div>
        </fieldset>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}
