"use client";

import React, { useMemo, useState } from "react";
import { Button, Field, FormError, Input } from "@compute-hub/ui";
import { randomSecret, readCompose, type ComposeResult } from "@/lib/compose";
import type { AppDraft } from "@/lib/own-app";
import { SecretInput } from "@/components/secret-fields";

function Remarks({ items, tone }: { items: string[]; tone: string }) {
  return (
    <ul className="space-y-2">
      {items.map((x) => (
        <li key={x} className="flex max-w-prose items-start gap-3 text-sm break-words text-foreground">
          <span aria-hidden className={`mt-1.5 h-2 w-2 shrink-0 rounded-[2px] ${tone}`} />
          {x}
        </li>
      ))}
    </ul>
  );
}

/** Takes the Compose file that most apps offer. It is read here in the browser. */
export function ComposeForm({ onReady }: { onReady: (draft: AppDraft) => void }) {
  const [source, setSource] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});

  const { result, error } = useMemo((): { result?: ComposeResult; error?: string } => {
    if (!source.trim()) return {};
    try {
      return { result: readCompose(source, values) };
    } catch (err) {
      return { error: err instanceof Error ? err.message : "This file could not be read" };
    }
  }, [source, values]);

  const next = (e: React.FormEvent) => {
    e.preventDefault();
    if (!result) return;
    // Made up only now, so that every container gets the same one.
    const all = { ...values };
    for (const v of result.variables) if (v.secret && !all[v.name] && !v.fallback) all[v.name] = randomSecret();
    onReady(readCompose(source, all).draft);
  };

  return (
    <form onSubmit={next} className="max-w-3xl space-y-6">
      <Field label="Compose file" htmlFor="compose" hint="The content of docker-compose.yml from the website of the app. You can check and change everything in the next step.">
        <textarea
          id="compose"
          rows={14}
          required
          spellCheck={false}
          autoCapitalize="none"
          value={source}
          onChange={(e) => setSource(e.target.value)}
          placeholder={"services:\n  app:\n    image: …"}
          className="w-full rounded-lg border border-border bg-background p-2.5 font-mono text-xs text-foreground placeholder:text-subtle-foreground focus-visible:border-accent focus-visible:ring-2 focus-visible:ring-accent/25 focus-visible:outline-none max-sm:text-[16px]"
        />
      </Field>
      <FormError>{error}</FormError>
      {result && result.variables.length > 0 && (
        <fieldset className="space-y-4">
          <legend className="text-sm font-medium text-foreground">Left open by the file</legend>
          <div className="grid gap-4 sm:grid-cols-2">
            {result.variables.map((v) => {
              const props = { id: `var-${v.name}`, value: values[v.name] ?? "", onChange: (e: React.ChangeEvent<HTMLInputElement>) => setValues((p) => ({ ...p, [v.name]: e.target.value })) };
              return (
                <Field key={v.name} label={v.name} htmlFor={props.id}>
                  {v.secret ? <SecretInput {...props} placeholder={v.fallback ? "Value from the file" : "Empty: Orbit makes one up"} /> : <Input {...props} autoCapitalize="none" autoCorrect="off" spellCheck={false} placeholder={v.fallback} />}
                </Field>
              );
            })}
          </div>
        </fieldset>
      )}
      {result && result.problems.length > 0 && (
        <div className="space-y-3">
          <p className="text-sm font-medium text-foreground">This app will probably not work here</p>
          <Remarks items={result.problems} tone="bg-danger" />
        </div>
      )}
      {result && result.notes.length > 0 && (
        <div className="space-y-3">
          <p className="text-sm font-medium text-foreground">Different from the file</p>
          <Remarks items={result.notes} tone="bg-warning" />
        </div>
      )}
      <Button type="submit" disabled={!result}>
        {result && result.problems.length > 0 ? "Continue anyway" : "Continue"}
      </Button>
    </form>
  );
}
