import assert from "node:assert/strict";
import test from "node:test";
import type { EnergyBucket, EnergyReport } from "@compute-hub/api-client";
import { energyAxis, energyBars, formatCost, formatEnergy, formatHours, formatWatts, project30Days, priceOn, today, typedNumber } from "./energy.ts";

test("amounts are short and never pretend to be zero", () => {
  assert.equal(formatWatts(4.26), "4.3 W");
  assert.equal(formatWatts(52.4), "52 W");
  assert.equal(formatEnergy(0.4), "under 1 Wh");
  assert.equal(formatEnergy(999.7), "1.00 kWh");
  assert.equal(formatEnergy(12_340), "12.34 kWh");
  assert.equal(formatCost(0.001), "under CHF 0.01");
  assert.equal(formatCost(0), "CHF 0.00");
  assert.equal(formatHours(90 * 60), "1.5 h");
  assert.equal(energyAxis(2000)(500), "0.5 kWh");
});

const bucket = (b: Partial<EnergyBucket>): EnergyBucket => ({ start: "2026-12-24T23:00:00Z", wh: 0, estimated_wh: 0, parts_wh: 0, seconds: 0, ...b });
const report = (basis: "total" | "parts", buckets: EnergyBucket[]) => ({ per: "day", basis, buckets }) as EnergyReport;

test("bars tell measured, estimated and missing apart", () => {
  const [none, zero, mixed, guess] = energyBars(
    report("total", [bucket({}), bucket({ seconds: 3600 }), bucket({ wh: 100, estimated_wh: 40, seconds: 60, cost_chf: 0.03 }), bucket({ wh: 50, estimated_wh: 50, seconds: 60 })])
  );
  assert.equal(none.missing, true);
  assert.equal(zero.missing, false);
  assert.deepEqual([mixed.value, mixed.soft, mixed.note], [100, 40, "40 Wh of it estimated, CHF 0.03"]);
  assert.equal(guess.note, "estimated");
});

test("parts are shown only when nothing covers the whole device", () => {
  assert.equal(energyBars(report("total", [bucket({ wh: 10, parts_wh: 99, seconds: 1 })]))[0].value, 10);
  assert.equal(energyBars(report("parts", [bucket({ parts_wh: 99 })]))[0].value, 99);
});

test("the price of a day", () => {
  const t = [{ from: "2027-01-01", chf_per_kwh: 0.3 }, { from: "2026-01-01", chf_per_kwh: 0.27 }];
  assert.equal(priceOn(t, "2025-06-01")?.chf_per_kwh, 0.27);
  assert.equal(priceOn(t, "2027-01-01")?.chf_per_kwh, 0.3);
  assert.equal(priceOn([], "2027-01-01"), undefined);
});

test("typed numbers and days", () => {
  assert.equal(typedNumber(" 0,2941 "), 0.2941);
  assert.equal(typedNumber("12 W"), null);
  assert.equal(typedNumber(""), null);
  assert.equal(today(new Date(2026, 0, 5)), "2026-01-05");
});

test("30-day outlook uses the effective CHF tariff and preserves an unknown price", () => {
  const prices = [{ from: "2026-01-01", chf_per_kwh: 0.25 }, { from: "2027-01-01", chf_per_kwh: 0.5 }];
  assert.deepEqual(project30Days(100, prices, "2026-12-31"), { wh: 72000, cost: 18 });
  assert.deepEqual(project30Days(100, prices, "2027-01-01"), { wh: 72000, cost: 36 });
  assert.equal(project30Days(100, [], "2026-12-31").cost, undefined);
});
