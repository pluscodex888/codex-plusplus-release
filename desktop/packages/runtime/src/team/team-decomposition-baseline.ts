import { canonicalJSON, parseTeamJSON, teamBytesDigest, teamIdentifier } from "./team-context-protocol";
import type { TeamDynamicTool, TeamModelGrant } from "./team-owned-provider";

const LIMIT = 2 * 1024 * 1024;
const text = { type: "string" };
const texts = { type: ["array", "null"], items: text };
const fields = {
  boundary: { boundary_id: text, name: text, surfaces: texts, scope: text },
  task: { task_id: text, goal: text, dependencies: texts, execution_owner: text, acceptance_owner: text,
    input_refs: texts, output_refs: texts, interface_contract: text, acceptance_ids: texts, write_scope: texts, next_action: text },
  risk: { risk: text, impact: text, owner: text, resume_condition: text },
};
const objectSchema = (properties: Record<string, unknown>, optional: string[] = []) => ({
  type: "object", properties, required: Object.keys(properties).filter(key => !optional.includes(key)), additionalProperties: false,
});
const candidateFields = {
  schema_version: { type: "integer", enum: [1] }, state: { type: "string", enum: ["candidate"] },
  project_id: text, blueprint_id: text, revision: { type: "integer", minimum: 1 }, digest: { type: "string", enum: [""] }, scope_digest: text,
  boundaries: { type: "array", minItems: 1, items: objectSchema(fields.boundary) },
  tasks: { type: "array", minItems: 1, items: objectSchema(fields.task) },
  risks: { type: ["array", "null"], items: objectSchema(fields.risk) }, known_unknowns: texts,
  budget_estimate: text, next_action: text,
};
export const TEAM_DECOMPOSITION_TOOL: TeamDynamicTool = {
  type: "function", name: "team_prepare_decomposition_baseline", logicalName: "prepare_decomposition_baseline",
  description: "Compute the canonical digest of your initial heavy-project blueprint candidate. Pass the complete candidate with digest empty. Returns a candidate, not approval or completed work. Copy the returned decomposition_baseline into the final RoleResult. No file, shell, network or HANDOFF writes.",
  inputSchema: objectSchema({ candidate: objectSchema(candidateFields, ["scope_digest"]) }),
};

function invalid(): never { throw Error("team_decomposition_prepare_invalid"); }
function object(value: unknown, keys: string[], optional: string[] = []): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value) || Object.getPrototypeOf(value) !== Object.prototype) invalid();
  const result = value as Record<string, unknown>;
  if (Object.keys(result).some(key => !keys.includes(key)) || keys.some(key => !optional.includes(key) && !Object.hasOwn(result, key))) invalid();
  return result;
}
function stringList(value: unknown): void {
  if (value !== null && (!Array.isArray(value) || value.some(item => typeof item !== "string"))) invalid();
}
function rows(value: unknown, shape: Record<string, unknown>, arrays: string[], nonempty = false): void {
  if (value === null && !nonempty) return;
  if (!Array.isArray(value) || (nonempty && !value.length)) invalid();
  for (const row of value as unknown[]) {
    const item = object(row, Object.keys(shape));
    for (const key of Object.keys(shape)) {
      if (arrays.includes(key)) stringList(item[key]);
      else if (typeof item[key] !== "string") invalid();
    }
  }
}

/** Match the typed Go DTO, including its sole omitempty field and null vs [].
 * The request object is never mutated; server admission still validates the DAG,
 * role availability, references and frozen heavy-project authority. */
export function prepareTeamDecompositionBaseline(args: unknown, projectID: string): Record<string, unknown> {
  const raw = canonicalJSON(args);
  if (Buffer.byteLength(raw, "utf8") > LIMIT) invalid();
  const input = object(parseTeamJSON(raw), ["candidate"]);
  const candidate = object(input.candidate, Object.keys(candidateFields), ["scope_digest"]);
  if (candidate.schema_version !== 1 || candidate.state !== "candidate" || candidate.project_id !== projectID
    || candidate.digest !== "" || !Number.isSafeInteger(candidate.revision) || Number(candidate.revision) < 1) invalid();
  teamIdentifier(candidate.project_id); teamIdentifier(candidate.blueprint_id);
  for (const key of ["budget_estimate", "next_action"]) if (typeof candidate[key] !== "string" || !(candidate[key] as string).trim()) invalid();
  if (candidate.scope_digest !== undefined && candidate.scope_digest !== "") teamIdentifier(candidate.scope_digest);
  if (candidate.scope_digest === "") delete candidate.scope_digest;
  rows(candidate.boundaries, fields.boundary, ["surfaces"], true);
  rows(candidate.tasks, fields.task, ["dependencies", "input_refs", "output_refs", "acceptance_ids", "write_scope"], true);
  rows(candidate.risks, fields.risk, []); stringList(candidate.known_unknowns);
  candidate.digest = teamBytesDigest(canonicalJSON(candidate));
  const result = { schema_version: 1, decomposition_baseline: candidate };
  if (Buffer.byteLength(JSON.stringify(result), "utf8") > LIMIT) invalid();
  return result;
}

/** Constructed only from an already verified frozen role bundle. The current
 * grant/owner/epoch is rechecked by the ordinary pre-tool gate on every call. */
export class TeamDecompositionPolicy {
  readonly projectID: string;
  constructor(bundle: Record<string, unknown>, grant: TeamModelGrant, projectID: string) {
    const role = bundle.role_snapshot as Record<string, unknown> | undefined;
    if (bundle.schema_version !== 1 || bundle.run_id !== grant.run_id || bundle.task_id !== grant.task_id
      || bundle.project_id !== projectID || role?.role_key !== "technical_expert" || bundle.purpose !== "initial_decomposition"
      || !["discovery", "draft"].includes(String(bundle.activity_kind)) || (bundle.write_paths !== null && (!Array.isArray(bundle.write_paths) || bundle.write_paths.length !== 0))
      || !Array.isArray(bundle.allowed_tools) || !bundle.allowed_tools.includes("prepare_decomposition_baseline")
      || !Number.isSafeInteger(bundle.remaining_model_steps) || Number(bundle.remaining_model_steps) < 2) invalid();
    this.projectID = teamIdentifier(projectID);
  }
  prepare(args: unknown): Record<string, unknown> { return prepareTeamDecompositionBaseline(args, this.projectID); }
}
