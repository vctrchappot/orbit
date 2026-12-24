"use client";

import React from "react";
import { Input } from "@compute-hub/ui";
import { useApp } from "./app-provider";

type InputProps = Omit<React.ComponentProps<typeof Input>, "type" | "autoComplete">;

/**
 * Asks for the Orbit password again. The hidden user name tells password
 * managers which login this is; without it they offer to save a new one.
 */
export function PasswordInput(props: InputProps) {
  const { user } = useApp();
  return (
    <>
      <input type="text" name="username" autoComplete="username" value={user?.email ?? ""} readOnly hidden />
      <Input name="password" {...props} type="password" autoComplete="current-password" />
    </>
  );
}

/**
 * A masked field for tokens and other secrets that are not the Orbit password.
 * It is no password field, so password managers neither fill nor save it.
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
