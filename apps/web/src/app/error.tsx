"use client";

import { useEffect } from "react";
import { Button, EmptyState } from "@compute-hub/ui";

export default function PageError({ error, reset }: { error: Error; reset: () => void }) {
  useEffect(() => {
    console.error(error);
  }, [error]);
  return (
    <EmptyState
      title="This page could not be shown"
      description="Something in it broke. Your devices are not affected."
      action={
        <div className="flex gap-2">
          <Button onClick={reset}>Try again</Button>
          <Button variant="secondary" onClick={() => window.location.reload()}>
            Reload
          </Button>
        </div>
      }
    />
  );
}
