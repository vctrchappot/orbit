"use client";

import React from "react";
import { Input } from "@compute-hub/ui";

type InputProps = Omit<React.ComponentProps<typeof Input>, "type" | "autoComplete">;

/**
 * A masked field for tokens and for confirming the Orbit password. It is no
 * password field: password managers take a confirmation for a changed login and
 * offer to save it. Only the sign-in form is meant for them.
 */
export function SecretInput({ style, ...props }: InputProps) {
  return (
    <Input
      autoCapitalize="none"
      autoCorrect="off"
      spellCheck={false}
      data-1p-ignore=""
      data-lpignore="true"
      data-bwignore="true"
      {...props}
      type="text"
      autoComplete="off"
      style={{ ...style, WebkitTextSecurity: "disc" } as React.CSSProperties}
    />
  );
}
