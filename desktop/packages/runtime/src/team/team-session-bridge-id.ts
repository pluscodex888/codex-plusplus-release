// New API common.GetUUID persists compact lower-case hex. Existing bridge
// intents using the older hyphenated UUID form remain valid during recovery.
const BRIDGE_ID = /^(?:[a-f0-9]{32}|[a-f0-9]{8}-[a-f0-9]{4}-[1-5][a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12})$/;

export function isTeamSessionBridgeId(value: unknown): value is string {
  // Exact length also rejects the final newline that JavaScript's $ may match.
  return typeof value === "string" && (value.length === 32 || value.length === 36) && BRIDGE_ID.test(value);
}
