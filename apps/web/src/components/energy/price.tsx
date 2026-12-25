"use client";

import React, { useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import type { EnergyTariff } from "@compute-hub/api-client";
import { Button, Field, FormError, Input, Row, Section } from "@compute-hub/ui";
import { api } from "@/lib/api";
import { priceOn, today, typedNumber } from "@/lib/energy";
import { errorText } from "@/lib/use-automations";
import { useApp } from "@/components/app-provider";
import { Modal } from "@/components/modal";

const dayText = (iso: string) => new Date(`${iso}T12:00:00`).toLocaleDateString([], { day: "numeric", month: "long", year: "numeric" });
const priceText = (t: EnergyTariff) => `CHF ${t.chf_per_kwh.toFixed(4).replace(/(\.\d\d\d*?)0+$/, "$1")} per kWh`;

function PriceModal({ tariffs, onClose, onSaved }: { tariffs: EnergyTariff[]; onClose: () => void; onSaved: () => void }) {
  const { toast } = useApp();
  const [rows, setRows] = useState(() =>
    tariffs.length ? tariffs.map((t) => ({ from: t.from, price: String(t.chf_per_kwh) })) : [{ from: `${today().slice(0, 4)}-01-01`, price: "" }]
  );
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const edit = (i: number, patch: Partial<(typeof rows)[number]>) => setRows((r) => r.map((x, k) => (k === i ? { ...x, ...patch } : x)));

  const save = async (e: React.FormEvent) => {
    e.preventDefault();
    const out: EnergyTariff[] = [];
    for (const r of rows) {
      const price = typedNumber(r.price);
      if (!r.from || price === null) return setError("Each line needs a day and a price such as 0.29.");
      out.push({ from: r.from, chf_per_kwh: price });
    }
    setBusy(true);
    setError("");
    try {
      await api.setEnergyTariffs(out);
      toast("Price saved", "success");
      onSaved();
    } catch (err) {
      setError(errorText(err, "The price could not be saved"));
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title="Electricity price"
      description="Take the full price per kWh from your bill, with grid use and taxes. When it changes, add a line: past energy keeps the price of its time."
      className="sm:max-w-md"
      footer={
        <>
          <Button variant="outline" onClick={onClose} className="w-full sm:w-auto">
            Cancel
          </Button>
          <Button type="submit" form="energy-price" loading={busy} className="w-full sm:w-auto">
            Save
          </Button>
        </>
      }
    >
      <form id="energy-price" onSubmit={save} className="space-y-4">
        {rows.map((r, i) => (
          <div key={i} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-end gap-3">
            <Field label="From" htmlFor={`price-from-${i}`}>
              <Input id={`price-from-${i}`} type="date" required value={r.from} onChange={(e) => edit(i, { from: e.target.value })} />
            </Field>
            <Field label="CHF per kWh" htmlFor={`price-${i}`}>
              <Input id={`price-${i}`} inputMode="decimal" required value={r.price} onChange={(e) => edit(i, { price: e.target.value })} placeholder="0.29" />
            </Field>
            <Button variant="ghost" size="icon" aria-label={`Remove price ${i + 1}`} onClick={() => setRows((x) => x.filter((_, k) => k !== i))}>
              <Trash2 className="h-4 w-4" />
            </Button>
          </div>
        ))}
        {rows.length === 0 && <p className="text-sm text-muted-foreground">Without a price, Orbit shows no cost.</p>}
        <Button variant="secondary" onClick={() => setRows((x) => [...x, { from: today(), price: "" }])}>
          <Plus className="h-3.5 w-3.5" /> Add a price
        </Button>
        <FormError>{error}</FormError>
      </form>
    </Modal>
  );
}

export function PriceSection({ tariffs, onSaved }: { tariffs: EnergyTariff[]; onSaved: () => void }) {
  const { user } = useApp();
  const [editing, setEditing] = useState(false);
  const current = priceOn(tariffs, today());
  const others = tariffs.filter((t) => t !== current);
  return (
    <div id="price" className="scroll-mt-20">
      <Section title="Electricity price">
        <Row
          title={current ? priceText(current) : "No price yet"}
          description={current ? `Since ${dayText(current.from)}` : "Orbit shows the cost once it knows what a kWh costs you."}
          action={
            user?.role === "admin" && (
              <Button variant="secondary" onClick={() => setEditing(true)}>
                {current ? "Change" : "Set price"}
              </Button>
            )
          }
        />
        {others.map((t) => (
          <Row key={t.from} title={<span className="font-normal text-muted-foreground">{priceText(t)}</span>} description={`From ${dayText(t.from)}`} />
        ))}
      </Section>
      {editing && (
        <PriceModal
          tariffs={tariffs}
          onClose={() => setEditing(false)}
          onSaved={() => {
            setEditing(false);
            onSaved();
          }}
        />
      )}
    </div>
  );
}
