import { createPrivateKey, createPublicKey, sign } from "node:crypto";

/** Separate from display reporting. Kept exclusively in the main-process
 * native user-action adapter, never an IPC/tool or general signing endpoint. */
export function existingTeamVisualDecisionIdentity(ports: { readExistingKey(): Buffer; assertHost(): void }) {
  const read = () => {
    ports.assertHost(); const raw = ports.readExistingKey();
    try {
      const key = createPrivateKey(raw); if (key.asymmetricKeyType !== "ed25519") throw Error("team_visual_decision_identity_invalid");
      const der = Buffer.from(createPublicKey(key).export({ format: "der", type: "spki" }));
      if (der.length !== 44 || der.subarray(0, 12).toString("hex") !== "302a300506032b6570032100") throw Error("team_visual_decision_identity_invalid");
      ports.assertHost(); return { key, publicKey: der.subarray(12).toString("base64") };
    } finally { raw.fill(0); }
  };
  const devicePublicKey = read().publicKey;
  return { devicePublicKey, async sign(message: Uint8Array, check: () => void): Promise<Uint8Array> {
    const bytes = Buffer.from(message), text = bytes.toString("ascii");
    if (!Buffer.from(text, "ascii").equals(bytes) || !/^team-visual-(?:user|revoke)-event\/v1\n[a-f0-9]{64}(?![\s\S])/.test(text)) throw Error("team_visual_decision_signing_domain_invalid");
    check(); const current = read(); if (current.publicKey !== devicePublicKey) throw Error("team_visual_decision_identity_changed");
    check(); ports.assertHost(); const result = sign(null, bytes, current.key); check(); ports.assertHost(); return result;
  } };
}
