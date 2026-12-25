import nacl from "tweetnacl";
import bcrypt from "bcrypt-pbkdf";

/**
 * SSH keys made in the browser. The private half is encrypted with a passphrase
 * and handed to the user as a file in the format of ssh-keygen; Orbit receives
 * only the public half.
 */

const MAGIC = "openssh-key-v1\0";
const TYPE = "ssh-ed25519";
const CIPHER = "aes256-ctr";
/** Work per guess of the passphrase; ssh-keygen uses 16 to 24. */
const ROUNDS = 24;
export const MIN_PASSPHRASE = 10;

export interface NewKey {
  /** What goes to devices, without a comment. */
  publicKey: string;
  /** The encrypted key file. Must not leave this browser except as a download. */
  privateKey: string;
}

const text = new TextEncoder();

function join(...parts: Uint8Array[]): Uint8Array<ArrayBuffer> {
  const out = new Uint8Array(parts.reduce((n, p) => n + p.length, 0));
  let at = 0;
  for (const p of parts) {
    out.set(p, at);
    at += p.length;
  }
  return out;
}

function uint32(n: number): Uint8Array {
  return Uint8Array.of((n >>> 24) & 255, (n >>> 16) & 255, (n >>> 8) & 255, n & 255);
}

/** A length and the bytes, as SSH writes every value. */
function field(v: Uint8Array | string): Uint8Array {
  const bytes = typeof v === "string" ? text.encode(v) : v;
  return join(uint32(bytes.length), bytes);
}

function base64(bytes: Uint8Array): string {
  let s = "";
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s);
}

/** Makes an Ed25519 key pair. Takes about a second, on purpose: so does every guess of the passphrase. */
export async function createKey(comment: string, passphrase: string): Promise<NewKey> {
  if (passphrase.length < MIN_PASSPHRASE) throw new Error(`The passphrase needs at least ${MIN_PASSPHRASE} characters.`);
  if (!globalThis.crypto?.subtle) throw new Error("This browser only creates keys on a secure connection (HTTPS).");
  const pair = nacl.sign.keyPair();
  const publicBlob = join(field(TYPE), field(pair.publicKey));
  const check = crypto.getRandomValues(new Uint8Array(4));
  let plain = join(check, check, publicBlob, field(pair.secretKey), field(comment));
  const padding = (16 - (plain.length % 16)) % 16;
  plain = join(plain, Uint8Array.from({ length: padding }, (_, i) => i + 1));

  const salt = crypto.getRandomValues(new Uint8Array(16));
  const derived = new Uint8Array(48);
  const pass = text.encode(passphrase);
  if (bcrypt.pbkdf(pass, pass.length, salt, salt.length, derived, derived.length, ROUNDS) !== 0) throw new Error("The passphrase could not be used.");
  const key = await crypto.subtle.importKey("raw", derived.slice(0, 32), "AES-CTR", false, ["encrypt"]);
  const secret = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-CTR", counter: derived.slice(32), length: 128 }, key, plain));

  const file = join(
    text.encode(MAGIC),
    field(CIPHER),
    field("bcrypt"),
    field(join(field(salt), uint32(ROUNDS))),
    uint32(1),
    field(publicBlob),
    field(secret)
  );
  for (const bytes of [plain, derived, pair.secretKey, pass]) bytes.fill(0);
  const lines = base64(file).match(/.{1,70}/g) ?? [];
  return {
    publicKey: `${TYPE} ${base64(publicBlob)}`,
    privateKey: ["-----BEGIN OPENSSH PRIVATE KEY-----", ...lines, "-----END OPENSSH PRIVATE KEY-----", ""].join("\n"),
  };
}

/** A file name that works on every system. */
export function keyFileName(label: string): string {
  const name = label
    .normalize("NFKD")
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 40);
  return `orbit-${name || "key"}`;
}

/** Whether a pasted text is a private key, which must never be sent anywhere. */
export function isPrivateKey(value: string): boolean {
  return /PRIVATE KEY|PuTTY-User-Key-File/.test(value);
}
