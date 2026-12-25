"use client";

import Link from "next/link";
import { EmptyState, buttonVariants } from "@compute-hub/ui";

export default function NotFound() {
  return (
    <EmptyState
      title="This page does not exist"
      action={
        <Link href="/" className={buttonVariants({ variant: "secondary" })}>
          Go to the start page
        </Link>
      }
    />
  );
}
