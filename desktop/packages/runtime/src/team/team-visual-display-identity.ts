import { createPrivateKey, createPublicKey, sign } from "node:crypto";

/** An existing Answer-registered Host identity. This port cannot create,
 * rotate, rebind or persist keys and never exports private key material. */
export function existingTeamVisualDisplayIdentity(ports: {
  readExistingKey(): Buffer;
  assertHost(): void;
}): { devicePublicKey: string; sign(message: Uint8Array, check: () => void): Promise<Uint8Array> } {
  const read = () => {
    ports.assertHost();
    const bytes = ports.readExistingKey();
    try {
      const key = createPrivateKey(bytes);
      if (key.asymmetricKeyType !== "ed25519") throw Error("team_visual_display_identity_invalid");
      const der = Buffer.from(createPublicKey(key).export({ format: "der", type: "spki" }));
      if (der.length !== 44 || der.subarray(0, 12).toString("hex") !== "302a300506032b6570032100")
        throw Error("team_visual_display_identity_invalid");
      ports.assertHost();
      return { key, publicKey: der.subarray(12).toString("base64") };
    } finally { bytes.fill(0); }
  };
  const devicePublicKey = read().publicKey;
  return { devicePublicKey, async sign(message, check) {
    // A dedicated display domain only: this is not a general Host signing API.
    const bytes = Buffer.from(message);
    if (bytes.length !== 93 || !/^team-visual-display-event\/v1\n[a-f0-9]{64}$/.test(bytes.toString("ascii"))
      || !Buffer.from(bytes.toString("ascii"), "ascii").equals(bytes)) throw Error("team_visual_display_signing_domain_invalid");
    check();
    const current = read();
    if (current.publicKey !== devicePublicKey) throw Error("team_visual_display_identity_changed");
    check(); ports.assertHost();
    const signature = sign(null, bytes, current.key);
    check(); ports.assertHost();
    return signature;
  } };
}
