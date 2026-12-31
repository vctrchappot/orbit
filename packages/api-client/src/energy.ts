/** Where a power value comes from. `parts` never stands for the whole device. */
export type PowerKind = "wall" | "system" | "estimate" | "parts";

export interface PowerPart {
  component: "cpu" | "gpu" | "chip" | string;
  name?: string;
  watts: number;
}

/** The draw right now. Without `watts`, `note` says why. */
export interface DevicePower {
  inputs?: string[];
  uncertainty_percent?: number;
  watts?: number;
  kind?: PowerKind;
  source?: string;
  parts?: PowerPart[];
  note?: "on_mains" | "no_sensor" | "stale" | "agent_old" | string;
  /** The processor could tell, but only to the administrator of the device. */
  cpu_locked?: boolean;
}

export type EnergyPeriod = "hour" | "day" | "week" | "month";
export type EnergyState = "idle" | "load" | "job" | "off" | "unknown";
export type MeterKind = "shelly" | "tasmota" | "mystrom" | "homeassistant";

export interface EnergyUse {
  uncertainty_percent?: number;
  wh: number;
  /** How long there were values. */
  seconds: number;
  avg_watts?: number;
  min_watts?: number;
  max_watts?: number;
}

export interface EnergyBucket {
  uncertainty_percent?: number;
  sources?: PowerKind[];
  start: string;
  wh: number;
  /** The part of `wh` that was calculated and not measured. */
  estimated_wh: number;
  /** Processor and graphics only; not part of `wh`. */
  parts_wh: number;
  seconds: number;
  cost_chf?: number;
}

export interface EnergyTariff {
  /** YYYY-MM-DD */
  from: string;
  chf_per_kwh: number;
}

export interface EnergyReport {
  per: EnergyPeriod;
  from: string;
  to: string;
  buckets: EnergyBucket[];
  total: EnergyUse;
  estimated_wh: number;
  cost_chf?: number;
  parts: EnergyUse;
  kinds: Partial<Record<PowerKind, EnergyUse>>;
  /** What `states` is about. */
  basis: "total" | "parts";
  states: Partial<Record<EnergyState, EnergyUse>>;
  tariffs: EnergyTariff[];
}

export interface EnergyNow {
  source?: string;
  uncertainty_percent?: number;
  watts: number;
  kind: PowerKind;
}

export interface EnergyDeviceRow {
  device_id: string;
  now?: EnergyNow;
  total: EnergyUse;
  estimated_wh: number;
  cost_chf?: number;
  parts_wh: number;
}

export interface EnergyOverview {
  tracking: boolean;
  report: EnergyReport;
  devices: EnergyDeviceRow[];
  now: { uncertainty_percent?: number; watts: number; estimated_watts: number; devices: number; of_devices: number };
}

export interface EnergyMeter {
  kind: MeterKind;
  address: string;
  /** Channel of a Shelly, or the sensor in Home Assistant. */
  entity?: string;
  has_token?: boolean;
}

export type EnergyMeterInput = Omit<EnergyMeter, "has_token"> & { token?: string };

export interface EnergySettings {
  idle_watts?: number;
  max_watts?: number;
  meter?: EnergyMeter;
}

export interface EnergySettingsInput {
  idle_watts: number | null;
  max_watts: number | null;
  meter: EnergyMeterInput | null;
}

export interface DeviceEnergy {
  report: EnergyReport;
  now?: EnergyNow | null;
  meter_kind?: MeterKind;
  meter_error?: string;
  /** Only for administrators in the browser. */
  settings?: EnergySettings;
}
