"use client";

import React from "react";
import { Input } from "@compute-hub/ui";
import { useApp } from "@/components/app-provider";

type InputProps = Omit<React.ComponentProps<typeof Input>, "type" | "autoComplete" | "name">;

/**
 * The Orbit password, asked again before something sensitive. Password managers
 * offer the saved sign-in here. The account name goes with it, right before the
 * password and only visually hidden: without it they take the entry for a new
 * sign-in and offer to save it.
 */
export function PasswordInput(props: InputProps) {
  const { user } = useApp();
  return (
    <>
      <input
        type="text"
        name="username"
        autoComplete="username"
        value={user?.email ?? ""}
        readOnly
        tabIndex={-1}
        aria-hidden="true"
        className="sr-only"
      />
      <Input {...props} type="password" name="password" autoComplete="current-password" />
    </>
  );
}

/**
 * A masked field for tokens and passphrases. It is no password field, so that
 * password managers neither fill in the sign-in here nor offer to save it.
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

/** A password that is being set. Password managers offer to make and save one. */
export function NewPasswordInput(props: InputProps) {
  return <Input {...props} type="password" autoComplete="new-password" />;
}
