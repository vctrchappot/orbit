"use client";

import { useState } from "react";
import { ApiError, type Device } from "@compute-hub/api-client";
import { Button, Card, CardHeader, Field, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "./app-provider";

/** Group and tags, used to filter the device list. */
export function DeviceLabels({ device, onSaved }: { device: Device; onSaved: () => void }) {
  const { user, devices, toast } = useApp();
  const [group, setGroup] = useState(device.group);
  const [tags, setTags] = useState(device.tags.join(", "));
  const [busy, setBusy] = useState(false);
  const canEdit = user?.role === "admin" || user?.role === "operator";
  const groups = [...new Set(devices.map((d) => d.group).filter(Boolean))];
  const dirty = group !== device.group || tags !== device.tags.join(", ");

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await api.setDeviceLabels(device.id, group, tags.split(","));
      setGroup(res.device.group);
      setTags(res.device.tags.join(", "));
      toast("Saved", "success");
      onSaved();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Could not save", "error");
    } finally {
      setBusy(false);
    }
  };

  return (
    <Card>
      <CardHeader title="Group and tags" />
      <form onSubmit={save} className="space-y-3 px-4 py-3 sm:px-5">
        <Field label="Group" htmlFor="device-group">
          <Input id="device-group" list="device-groups" value={group} disabled={!canEdit} onChange={(e) => setGroup(e.target.value)} placeholder="e.g. Office" />
          <datalist id="device-groups">
            {groups.map((g) => (
              <option key={g} value={g} />
            ))}
          </datalist>
        </Field>
        <Field label="Tags" htmlFor="device-tags" hint="Separated by commas">
          <Input id="device-tags" value={tags} disabled={!canEdit} autoCapitalize="none" onChange={(e) => setTags(e.target.value)} placeholder="gpu, always-on" />
        </Field>
        {canEdit && (
          <Button type="submit" size="sm" loading={busy} disabled={!dirty}>
            Save
          </Button>
        )}
      </form>
    </Card>
  );
}
