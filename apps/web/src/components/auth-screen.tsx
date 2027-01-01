"use client";

import React, { useEffect, useState } from "react";
import { Eye, EyeOff } from "lucide-react";
import { ApiError } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, cn } from "@compute-hub/ui";
import { useAboveKeyboard } from "@/lib/keyboard";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { SecretInput } from "@/components/secret-fields";
import { Logo } from "@/components/logo";

export function AuthScreen() {
  const { authStatus, refreshAuth, toast } = useApp();
  const area = useAboveKeyboard();
  const isSetup = Boolean(authStatus?.needs_setup);

  const [setupToken, setSetupToken] = useState("");
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  // The browser looked for the field before the page got shorter.
  useEffect(() => {
    if (area) document.activeElement?.scrollIntoView({ block: "nearest" });
  }, [area]);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      if (isSetup) {
        await api.setupAdmin({ setup_token: setupToken.trim(), email: email.trim(), name: name.trim() || "Owner", password });
        toast("Account created", "success");
      } else {
        await api.login(email.trim(), password);
      }
      await refreshAuth();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Orbit does not answer. Check that Tailscale is connected.");
    } finally {
      setBusy(false);
    }
  };

  const strength = password.length === 0 ? 0 : password.length < 12 ? 1 : password.length < 16 ? 2 : 3;

  return (
    // Scrolls on its own, so that the browser has no page to push around for the keyboard.
    <main style={area ? { top: area.top, height: area.height } : undefined} className="fixed inset-x-0 top-0 h-dvh overflow-y-auto overscroll-contain">
      <div className={cn("pt-safe mx-auto flex min-h-full w-full max-w-sm flex-col justify-center px-6 pt-10", area ? "pb-4" : "pb-[12dvh]")}>
        <Logo className="h-9 w-9" />
        <h1 className="mt-6 text-2xl font-semibold tracking-[-0.02em] text-foreground">{isSetup ? "Set up Orbit" : "Sign in to Orbit"}</h1>
        {isSetup && (
          <p className="mt-2 text-sm text-muted-foreground">
            Create the first account. The setup token is in the log of the server, on the line with{" "}
            <code className="font-mono text-xs text-foreground">setup_token=</code>.
          </p>
        )}
        <form onSubmit={submit} className="mt-6 space-y-4" noValidate={false}>
          {isSetup && (
            <>
              <Field
                label="Setup token"
                htmlFor="setup-token"
              >
                <SecretInput
                  id="setup-token"
                  required
                  value={setupToken}
                  onChange={(e) => setSetupToken(e.target.value)}
                  className="font-mono text-sm"
                  autoFocus
                />
              </Field>
              <Field label="Your name" htmlFor="setup-name">
                <Input id="setup-name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Owner" autoComplete="name" />
              </Field>
            </>
          )}

          <Field label="Email" htmlFor="auth-email">
            <Input
              id="auth-email"
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="you@example.com"
              name="username"
              autoComplete="username"
              autoFocus={!isSetup}
              inputMode="email"
              autoCapitalize="none"
            />
          </Field>

          <Field label="Password" htmlFor="auth-password">
            <div className="relative">
              <Input
                id="auth-password"
                name="password"
                type={showPassword ? "text" : "password"}
                required
                minLength={isSetup ? 12 : 1}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={isSetup ? "At least 12 characters" : ""}
                autoComplete={isSetup ? "new-password" : "current-password"}
                className="pr-10"
              />
              <button
                type="button"
                onClick={() => setShowPassword((v) => !v)}
                aria-label={showPassword ? "Hide password" : "Show password"}
                aria-pressed={showPassword}
                className="absolute top-1/2 right-1.5 flex h-8 w-8 -translate-y-1/2 items-center justify-center rounded-md text-subtle-foreground hover:text-foreground"
              >
                {showPassword ? <EyeOff className="h-4 w-4" /> : <Eye className="h-4 w-4" />}
              </button>
            </div>
            {isSetup && (
              <div className="flex gap-1 pt-1" aria-hidden="true">
                {[1, 2, 3].map((i) => (
                  <span
                    key={i}
                    className={`h-1 flex-1 rounded-full transition-colors ${
                      strength >= i ? (strength === 1 ? "bg-danger" : strength === 2 ? "bg-warning" : "bg-success") : "bg-muted"
                    }`}
                  />
                ))}
              </div>
            )}
          </Field>

          <FormError>{error}</FormError>

          <Button type="submit" size="lg" className="w-full" loading={busy}>
            {isSetup ? "Create account" : "Sign in"}
          </Button>
        </form>
      </div>
    </main>
  );
}
