"use client";

import React from "react";
import Link from "next/link";
import { ArrowRight, CircleDashed, Clock } from "lucide-react";
import { Badge, Card, SectionHeader, buttonVariants } from "@compute-hub/ui";

export function PlannedModulePage({
  title,
  description,
  phase,
  icon,
  extensionPoint,
  capabilities,
}: {
  title: string;
  description: string;
  phase: string;
  icon: React.ReactNode;
  extensionPoint: string;
  capabilities: Array<{ name: string; detail: string }>;
}) {
  return (
    <div className="space-y-6">
      <SectionHeader
        eyebrow="Coming soon"
        title={title}
        description={description}
        actions={
          <Badge tone="neutral">
            <Clock className="h-3 w-3" />
            Planned for {phase}
          </Badge>
        }
      />

      <Card className="relative overflow-hidden">
        <div
          aria-hidden
          className="pointer-events-none absolute inset-0 opacity-60 [background-image:radial-gradient(circle_at_1px_1px,var(--border)_1px,transparent_0)] [background-size:18px_18px] [mask-image:linear-gradient(to_left,black,transparent_70%)]"
        />
        <div className="relative flex flex-col gap-4 p-5 sm:flex-row sm:items-start sm:p-6">
          <div className="flex h-11 w-11 shrink-0 items-center justify-center rounded-xl border border-accent/20 bg-accent/10 text-accent [&_svg]:h-5 [&_svg]:w-5">
            {icon}
          </div>
          <div className="space-y-2">
            <h2 className="text-sm font-semibold text-foreground">Not built yet</h2>
            <p className="max-w-2xl text-sm leading-relaxed text-muted-foreground">
              Compute Hub never simulates infrastructure it can&apos;t actually control, so this page stays empty until the module ships. The backend
              boundary is already defined at{" "}
              <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-xs break-all text-foreground">{extensionPoint}</code>.
            </p>
            <div className="pt-2">
              <Link href="/devices" className={buttonVariants({ variant: "outline", size: "sm" })}>
                Go to devices
                <ArrowRight className="h-3.5 w-3.5" />
              </Link>
            </div>
          </div>
        </div>
      </Card>

      <div>
        <h3 className="mb-2 px-1 text-xs font-medium text-muted-foreground">What it will do</h3>
        <div className="grid gap-3 sm:grid-cols-2">
          {capabilities.map((cap) => (
            <Card key={cap.name} className="flex gap-3 p-4">
              <CircleDashed className="mt-0.5 h-4 w-4 shrink-0 text-subtle-foreground" />
              <div>
                <h4 className="text-sm font-medium text-foreground">{cap.name}</h4>
                <p className="mt-1 text-xs leading-relaxed text-muted-foreground">{cap.detail}</p>
              </div>
            </Card>
          ))}
        </div>
      </div>
    </div>
  );
}
