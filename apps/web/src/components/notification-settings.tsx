"use client";

import React, { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { formatRelativeTime, type NotificationKind, type NotificationPreferences, type NotificationSettings } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Row, Section, Skeleton } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { absoluteTime } from "@/lib/device";
import { disablePush, enablePush, pushSupport, thisDevice, type PushSupport } from "@/lib/push";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";

const KINDS: Record<NotificationKind, { title: string; text: string }> = {
  message: { title: "Workflow messages", text: "What a “Notify me” step says." },
  workflow: { title: "Automatic workflows that fail", text: "Runs you start by hand are left out." },
  service: { title: "Programs that stay stopped", text: "Only those set to “Keep running”, once three restarts did not help." },
  device: { title: "Disks that are almost full", text: "From 90 percent." },
  security: { title: "Security", text: "A new key, administrator or public port, a firewall that went off, many failed sign-ins, changes that were not kept." },
  ci: { title: "CI jobs that fail", text: "One message per run." },
  server: { title: "The Orbit server", text: "It was off, its daily backup is missing or an update failed." },
};

const SUPPORT: Record<Exclude<PushSupport, "ready">, string> = {
  install: "On an iPhone or iPad this needs Orbit on the home screen: tap Share, then Add to Home Screen, and open it from there.",
  blocked: "This browser blocks messages from Orbit. Allow them in its settings for this page, or in the notification settings of your device.",
  unsupported: "This browser cannot receive push messages.",
};

const RECENT = 5;

function QuietHours({ preferences, timezone, save }: { preferences: NotificationPreferences; timezone: string; save: (p: NotificationPreferences) => Promise<void> }) {
  const on = preferences.quiet_from !== "";
  const [from, setFrom] = useState(preferences.quiet_from || "22:00");
  const [to, setTo] = useState(preferences.quiet_to || "07:00");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const changed = on && (from !== preferences.quiet_from || to !== preferences.quiet_to);

  const apply = async (next: { quiet_from: string; quiet_to: string }) => {
    setBusy(true);
    setError("");
    try {
      await save({ ...preferences, ...next });
    } catch (err) {
      setError(errorText(err, "Could not save"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Section title="Quiet hours" description="Messages wait and arrive together afterwards.">
      <form
        className="flex flex-wrap items-end gap-3 border-b border-border py-4"
        onSubmit={(e) => {
          e.preventDefault();
          void apply({ quiet_from: from, quiet_to: to });
        }}
      >
        <Field label="From" htmlFor="quiet-from">
          <Input id="quiet-from" type="time" required value={from} onChange={(e) => setFrom(e.target.value)} className="w-28 max-sm:w-36" />
        </Field>
        <Field label="To" htmlFor="quiet-to">
          <Input id="quiet-to" type="time" required value={to} onChange={(e) => setTo(e.target.value)} className="w-28 max-sm:w-36" />
        </Field>
        {(!on || changed) && (
          <Button type="submit" variant="secondary" loading={busy}>
            {on ? "Save" : "Turn on"}
          </Button>
        )}
        {on && (
          <Button variant="ghost" disabled={busy} onClick={() => void apply({ quiet_from: "", quiet_to: "" })}>
            Turn off
          </Button>
        )}
        <p className="w-full text-sm text-muted-foreground">
          {on ? `On from ${preferences.quiet_from} to ${preferences.quiet_to}.` : "Off."} Times are those of the server ({timezone}).
        </p>
        <FormError>{error}</FormError>
      </form>
    </Section>
  );
}

/** What reaches this person outside of Orbit, where, and when. */
export function NotificationSettingsPanel() {
  const { toast } = useApp();
  const [data, setData] = useState<NotificationSettings | null>(null);
  const [failed, setFailed] = useState(false);
  const [support, setSupport] = useState<PushSupport>("ready");
  const [own, setOwn] = useState<string | null>(null);
  const [busy, setBusy] = useState("");
  const [all, setAll] = useState(false);

  const load = useCallback(async () => {
    try {
      const next = await api.getNotifications();
      setOwn(await thisDevice(next));
      setData(next);
      setSupport(pushSupport());
      setFailed(false);
    } catch {
      setFailed(true);
    }
  }, []);
  useEffect(() => {
    void load();
  }, [load]);

  if (failed && !data) return <p className="text-sm text-warning">The settings could not be loaded. Reload the page to try again.</p>;
  if (!data) return <Skeleton className="h-40" />;

  const run = async (key: string, fn: () => Promise<void>, fallback: string) => {
    setBusy(key);
    try {
      await fn();
    } catch (err) {
      toast(errorText(err, fallback), "error");
    } finally {
      setBusy("");
      await load();
    }
  };
  const save = async (p: NotificationPreferences) => {
    const res = await api.setNotificationPreferences(p);
    setData((d) => d && { ...d, preferences: res.preferences });
  };
  const toggle = (kind: NotificationKind) => {
    const muted = data.preferences.muted;
    void save({ ...data.preferences, muted: muted.includes(kind) ? muted.filter((k) => k !== kind) : [...muted, kind] }).catch((err) =>
      toast(errorText(err, "Could not save"), "error")
    );
  };

  const possible = support === "ready" && data.public_key !== "";
  const others = data.subscriptions.filter((s) => s.id !== own);
  const mine = data.subscriptions.find((s) => s.id === own);

  return (
    <>
      <Section title="On this device" description="Orbit reaches you here even while it is closed.">
        <Row
          title={own ? "Messages are on" : "Messages are off"}
          description={
            own ? (
              mine?.last_error ? (
                <span className="text-danger">The last one was not delivered: {mine.last_error}</span>
              ) : mine?.delivered_at ? (
                `Last message ${formatRelativeTime(mine.delivered_at)}`
              ) : undefined
            ) : support !== "ready" ? (
              SUPPORT[support]
            ) : data.public_key === "" ? (
              "This server cannot send push messages. Its log says why."
            ) : undefined
          }
          action={
            own ? (
              <>
                <Button
                  variant="secondary"
                  loading={busy === "test"}
                  onClick={() => void run("test", async () => (await api.testPush(own), toast("Test message sent", "success")), "Could not send the test message")}
                >
                  Send a test
                </Button>
                <Button variant="ghost" loading={busy === "off"} onClick={() => void run("off", disablePush, "Could not turn messages off")}>
                  Turn off
                </Button>
              </>
            ) : possible ? (
              <Button
                loading={busy === "on"}
                onClick={() =>
                  void run(
                    "on",
                    async () => {
                      if ((await enablePush(data.public_key)) === "refused") toast("Your device did not allow messages from Orbit", "error");
                    },
                    "Could not turn messages on"
                  )
                }
              >
                Turn on
              </Button>
            ) : undefined
          }
        />
      </Section>

      <Section title="What you hear about" description="Applies to all your devices. A problem is reported once, and once more when it is over.">
        <ul>
          {data.kinds.map((k) => (
            <li key={k} className="border-b border-border">
              <label className="flex items-center justify-between gap-4 py-3">
                <span className="min-w-0">
                  <span className="block text-sm font-medium text-foreground">{KINDS[k]?.title ?? k}</span>
                  <span className="block text-sm text-muted-foreground">{KINDS[k]?.text}</span>
                </span>
                <input type="checkbox" className="h-5 w-5 shrink-0" checked={!data.preferences.muted.includes(k)} onChange={() => toggle(k)} />
              </label>
            </li>
          ))}
        </ul>
      </Section>

      <QuietHours key={`${data.preferences.quiet_from}-${data.preferences.quiet_to}`} preferences={data.preferences} timezone={data.server_timezone} save={save} />

      {others.length > 0 && (
        <Section title={own ? "Your other devices" : "Your devices with messages"}>
          {others.map((s) => (
            <Row
              key={s.id}
              title={s.label}
              description={
                s.last_error ? (
                  <span className="text-danger">The last message was not delivered: {s.last_error}</span>
                ) : s.delivered_at ? (
                  `Last message ${formatRelativeTime(s.delivered_at)}`
                ) : (
                  `Added ${formatRelativeTime(s.created_at)}`
                )
              }
              action={
                <Button variant="danger-ghost" loading={busy === s.id} onClick={() => void run(s.id, () => api.unsubscribePush(s.id), "Could not remove the device")}>
                  Remove<span className="sr-only"> {s.label}</span>
                </Button>
              }
            />
          ))}
        </Section>
      )}

      <Section title="Latest messages">
        {data.recent.length === 0 ? (
          <p className="py-3 text-sm text-muted-foreground">None yet.</p>
        ) : (
          <>
            <ul>
              {(all ? data.recent : data.recent.slice(0, RECENT)).map((n) => (
                <li key={n.id} className="border-b border-border py-2.5 text-sm">
                  <div className="flex items-baseline justify-between gap-4">
                    <Link href={n.url || "/"} className="min-w-0 font-medium break-words text-foreground hover:underline">
                      {n.title}
                    </Link>
                    <time dateTime={n.created_at} title={absoluteTime(n.created_at)} className="shrink-0 text-muted-foreground">
                      {formatRelativeTime(n.created_at)}
                    </time>
                  </div>
                  {n.message && <p className="break-words text-muted-foreground">{n.message}</p>}
                </li>
              ))}
            </ul>
            {data.recent.length > RECENT && (
              <Button variant="ghost" className="mt-2 -ml-3" onClick={() => setAll((v) => !v)}>
                {all ? "Show fewer" : `Show all ${data.recent.length}`}
              </Button>
            )}
          </>
        )}
      </Section>
    </>
  );
}
