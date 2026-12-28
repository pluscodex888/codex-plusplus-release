import { canonicalJSON, teamBytesDigest } from "./team-context-protocol";
import { redactDiagnosticString } from "../diagnostic-sanitizer";

export interface TeamRoleFormatIssue { path: string; code: string }
type Shape = Record<string, unknown>;
const object = (value: unknown): value is Shape => !!value && typeof value === "object" && !Array.isArray(value);
const keys = new Set(["type", "properties", "required", "additionalProperties", "items", "const", "enum", "minItems"]);
const pointer = (base: string, key: string) => base + "/" + key.replace(/~/g, "~0").replace(/\//g, "~1");

/** A generic shape check of the server's digest-bound DTO schema, not another
 * RoleResult contract. Business evidence and acceptance remain server-owned. */
export class TeamRoleResultFormat {
  readonly schema: Shape;
  readonly digest: string;
  constructor(schema: unknown) {
    let nodes = 0;
    const inspect = (value: unknown, depth: number): void => {
      if (!object(value) || depth > 64 || ++nodes > 4096 || Object.keys(value).some(key => !keys.has(key))) unsupported();
      const shape = value as Shape;
      if (!["object", "array", "string", "integer", "number", "boolean"].includes(String(shape.type))) unsupported();
      if (shape.enum !== undefined && (!Array.isArray(shape.enum) || !shape.enum.length)) unsupported();
      if (shape.type === "object") {
        if (!object(shape.properties) || shape.additionalProperties !== false || !Array.isArray(shape.required)
          || shape.required.some(key => typeof key !== "string" || !Object.hasOwn(shape.properties as object, key))) unsupported();
        for (const child of Object.values(shape.properties as Shape)) inspect(child, depth + 1);
      } else if (shape.type === "array") {
        if (shape.minItems !== undefined && (!Number.isSafeInteger(shape.minItems) || Number(shape.minItems) < 0)) unsupported();
        inspect(shape.items, depth + 1);
      }
    };
    inspect(schema, 0);
    this.schema = JSON.parse(canonicalJSON(schema));
    this.digest = teamBytesDigest(canonicalJSON(this.schema));
  }
  check(value: unknown): TeamRoleFormatIssue[] {
    const issues: TeamRoleFormatIssue[] = [];
    const add = (path: string, code: string) => {
      if (issues.length < 32) issues.push({ path: path.length <= 512 ? redactDiagnosticString(path) : "", code });
    };
    const walk = (schema: Shape, current: unknown, path: string): void => {
      if (issues.length >= 32) return;
      const matches = schema.type === "object" ? object(current) : schema.type === "array" ? Array.isArray(current)
        : schema.type === "integer" ? Number.isSafeInteger(current) : schema.type === "number" ? typeof current === "number" && Number.isFinite(current)
        : typeof current === schema.type;
      if (!matches) { add(path, "type"); return; }
      if (Object.hasOwn(schema, "const") && canonicalJSON(current) !== canonicalJSON(schema.const)) add(path, "const");
      if (Array.isArray(schema.enum) && !schema.enum.some(entry => canonicalJSON(current) === canonicalJSON(entry))) add(path, "enum");
      if (schema.type === "object") {
        const properties = schema.properties as Shape, record = current as Shape;
        for (const key of schema.required as string[]) if (!Object.hasOwn(record, key)) add(pointer(path, key), "required");
        for (const key of Object.keys(record)) {
          if (!Object.hasOwn(properties, key)) add(pointer(path, key), "additional_property");
          else walk(properties[key] as Shape, record[key], pointer(path, key));
        }
      } else if (schema.type === "array") {
        const items = current as unknown[];
        if (items.length < Number(schema.minItems ?? 0)) add(path, "min_items");
        items.forEach((entry, index) => walk(schema.items as Shape, entry, pointer(path, String(index))));
      }
    };
    walk(this.schema, value, "");
    return issues;
  }
  correctionPrompt(issues: readonly TeamRoleFormatIssue[]): string {
    return "Your previous final report did not match the frozen server RoleResult format. Correct only that report, using the original task identities and the actual evidence already in this unchanged history. "
      + "No new tools, file changes, tests, reviews or work are allowed in this correction turn. Do not repeat any completed operation or invent missing evidence. "
      + "Return only the complete bare RoleResult JSON object matching the exact server schema below; this is not permission to claim acceptance or project completion. "
      + "The original grant, deadline and model-step budget still apply. Format errors (paths and codes only):\n" + JSON.stringify(issues)
      + "\nFrozen server role_result_json_schema:\n" + canonicalJSON(this.schema);
  }
}
function unsupported(): never { throw new Error("team_role_result_schema_unsupported"); }
