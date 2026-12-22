"use client";

import React, { useState } from "react";
import { Eye, EyeOff, Lock, ShieldCheck } from "lucide-react";
import { ApiError } from "@compute-hub/api-client";
import { Button, Card, Field, Input } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { useApp } from "@/components/app-provider";
import { Logo } from "@/components/logo";

export function AuthScreen() {
  const { authStatus, refreshAuth, toast } = useApp();
  const isSetup = Boolean(authStatus?.needs_setup);

  const [setupToken, setSetupToken] = useState("");
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [showPassword, setShowPassword] = useState(false);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError("");
    setBusy(true);
    try {
      if (isSetup) {
        await api.setupAdmin({ setup_token: setupToken.trim(), email: email.trim(), name: name.trim() || "Owner", password });
        toast("Admin account created. Welcome to Compute Hub", "success");
      } else {
        await api.login(email.trim(), password);
      }
      await refreshAuth();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Unable to reach the Compute Hub control plane.");
    } finally {
      setBusy(false);
    }
  };

  const strength = password.length === 0 ? 0 : password.length < 12 ? 1 : password.length < 16 ? 2 : 3;

  return (
    <div className="relative flex min-h-dvh flex-col items-center justify-center overflow-hidden bg-background px-4 py-12">
      {/* Quiet backdrop grid */}
      <div
        aria-hidden="true"
        className="pointer-events-none absolute inset-0 [background-image:linear-gradient(var(--border)_1px,transparent_1px),linear-gradient(90deg,var(--border)_1px,transparent_1px)] [background-size:48px_48px] [mask-image:radial-gradient(ellipse_at_top,black_0%,transparent_60%)]"
      />
      <div className="relative w-full max-w-sm space-y-6 motion-safe:animate-rise-in">
        <div className="flex flex-col items-center text-center">
          <Logo className="mb-5 h-10 w-10" />
          <h1 className="text-2xl font-semibold tracking-[-0.03em] text-foreground">
            {isSetup ? "Set up Compute Hub" : "Sign in to Compute Hub"}
          </h1>
          <p className="mt-1.5 max-w-xs text-[13px] leading-relaxed text-muted-foreground">
            {isSetup
              ? "Create the first admin account using the one-time token printed in the control plane's log."
              : "Your self-hosted control plane for the devices you own."}
          </p>
        </div>

        <Card className="p-5 sm:p-6">
          <form onSubmit={submit} className="space-y-4" noValidate={false}>
            {isSetup && (
              <>
                <Field
                  label="Setup token"
                  htmlFor="setup-token"
                  hint={<>Look for <code className="rounded bg-muted px-1 py-0.5 text-[10.5px]">setup_token=</code> in the core service output.</>}
                >
                  <Input
                    id="setup-token"
                    type="password"
                    required
                    value={setupToken}
                    onChange={(e) => setSetupToken(e.target.value)}
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono text-[13px]"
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
                autoComplete={isSetup ? "email" : "username"}
                autoFocus={!isSetup}
                inputMode="email"
                autoCapitalize="none"
              />
            </Field>

            <Field label="Password" htmlFor="auth-password">
              <div className="relative">
                <Input
                  id="auth-password"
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
                  className="absolute top-1/2 right-1.5 flex h-7 w-7 -translate-y-1/2 items-center justify-center rounded-md text-subtle-foreground hover:text-foreground"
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

            {error && (
              <p role="alert" className="rounded-lg border border-danger/25 bg-danger/10 px-3 py-2 text-xs text-danger">
                {error}
              </p>
            )}

            <Button type="submit" size="lg" className="w-full" loading={busy}>
              {isSetup ? "Create admin account" : "Sign in"}
            </Button>
          </form>
        </Card>

        <div className="flex items-center justify-center gap-4 text-[11px] text-subtle-foreground">
          <span className="inline-flex items-center gap-1.5">
            <Lock className="h-3 w-3" /> Self-hosted
          </span>
          <span className="inline-flex items-center gap-1.5">
            <ShieldCheck className="h-3 w-3" /> Tailscale-only access
          </span>
          {authStatus?.version && <span className="tabular-nums">v{authStatus.version}</span>}
        </div>
      </div>
    </div>
  );
}
