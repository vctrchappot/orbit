"use client";

import type { SecurityGrade } from "@compute-hub/api-client";
import { cn } from "@compute-hub/ui";
import { GRADE, SEVERITY } from "@/lib/security";

const INK = { success: "text-success", warning: "text-warning", danger: "text-danger" };

/** A score with its meaning in a word, so the colour never stands alone. */
export function Score({ score, grade, size = "md" }: { score: number; grade: SecurityGrade; size?: "md" | "lg" }) {
  if (!grade) return <span className="text-sm text-muted-foreground">Not checked yet</span>;
  const g = GRADE[grade];
  return (
    <span className="inline-flex items-baseline gap-2">
      <span className={cn("font-semibold tracking-[-0.02em] text-foreground tabular-nums", size === "lg" ? "text-3xl" : "text-lg")}>
        {score}
        <span className="sr-only"> of 100</span>
      </span>
      <span className={cn("text-sm font-medium", INK[g.tone])}>{g.label}</span>
    </span>
  );
}

export function ScoreExplained() {
  return (
    <details className="text-sm text-muted-foreground">
      <summary className="cursor-pointer py-2 hover:text-foreground">How the score works</summary>
      <p className="max-w-2xl pb-2">
        A device starts with 100 points and loses some for everything that could be better:{" "}
        {(["critical", "high", "medium", "low"] as const).map((s) => `${SEVERITY[s].label.toLowerCase()} ${SEVERITY[s].points}`).join(", ")}. From 85 it is good, below 60 or with
        something critical it is at risk. What Orbit cannot see is listed and does not count, so the score is a guide and no guarantee.
      </p>
    </details>
  );
}
