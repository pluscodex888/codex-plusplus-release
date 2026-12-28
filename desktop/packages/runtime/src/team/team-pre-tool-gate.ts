import { isAbsolute, relative } from "node:path";
import { TeamContextError, canonicalJSON, teamIdentifier } from "./team-context-protocol";

export interface TeamToolAuthority {
  ownerScope: string; authGeneration: string; executionId: string; workspaceEpoch: string;
  grantId: string; grantRevision: string; assignmentRevision: string; expiresAtMs: number;
  frozen: boolean; allowedTools: readonly string[]; allowedEffects: readonly ("read" | "write" | "network")[];
  canonicalWriteRoots: readonly string[]; allowedProcessHandles: readonly string[];
  executionBoundaryVerified: boolean; stdinBoundaryVerified: boolean;
}
export interface TeamToolOperation {
  operationId: string; ownerScope: string; authGeneration: string; executionId: string; workspaceEpoch: string;
  grantId: string; grantRevision: string; assignmentRevision: string; tool: string;
  effect: "read" | "write" | "network" | "unknown";
  canonicalPaths: readonly string[]; processHandle?: string; args: unknown;
  executionBackend?: "owned-sandbox" | "team-directory-broker/v1" | "windows-team-fixed-write/v1" | "windows-team-visual-composition/v1" | "windows-team-runtime-candidate/v1" | "windows-team-runtime-page-capture/v1" | "windows-team-command-test/v1";
}
export interface TeamOperationJournal {
  prepareOperation(operationId: string, executionId: string, input: string): "new" | "existing";
  finishOperation(operationId: string, state: "completed" | "failed" | "unknown", result: string): void;
  authRevoked(authGeneration: string): boolean;
  prepareImageSelfOperation?(operationId: string, executionId: string, input: string): "new" | "existing";
  claimImageSelfOperation?(operationId: string, input: string, bindingDigest: string): void;
}

/** Trusted executor facts from an operation that may already have taken effect. */
export class TeamToolExecutionUnknown extends Error {
  constructor(readonly result: unknown) { super("team_tool_execution_unknown"); }
}

/** Authority is supplied by the trusted grant verifier, never by tool arguments or the model. */
export class TeamPreToolGate {
  constructor(private readonly currentAuthority: (executionId: string) => TeamToolAuthority | undefined,
    private readonly journal: TeamOperationJournal, private readonly assertPhysicalWriteOwnership: () => void,
    private readonly now: () => number = Date.now) {}

  assertAuthorized(operation: TeamToolOperation): void { this.check(operation); }

  async runTaskFile<T>(operation: TeamToolOperation, journal: { prepare(input:string):void; claim(input:string,digest:string):void;
    finish(state:"completed"|"unknown",result:unknown):void }, admit:()=>Promise<{bindingSHA256:string}>, execute:()=>Promise<T>, failure:(error:unknown)=>unknown):Promise<T> {
    this.check(operation);
    if(operation.tool!=="verify_task_files"||operation.effect!=="read")deny("fixed file verification is unavailable");
    const input=canonicalJSON(operation);journal.prepare(input);
    const admission=await admit();this.check(operation);journal.claim(input,admission.bindingSHA256);
    try{const result=await execute();this.check(operation);journal.finish("completed",result);return result;}
    catch(error){journal.finish("unknown",failure(error));throw error;}
  }

  async run<T>(operation: TeamToolOperation, execute: () => Promise<T>, summarize: (result: T) => unknown): Promise<T> {
    teamIdentifier(operation.operationId); teamIdentifier(operation.executionId);
    this.check(operation);
    const input = canonicalJSON(operation);
    if (this.journal.prepareOperation(operation.operationId, operation.executionId, input) !== "new") {
      throw new TeamContextError("team_operation_reconcile_required", "existing operation must be reconciled, never replayed", 409);
    }
    // Re-read authoritative state after the durable pending write and before dispatch.
    try { this.check(operation); } catch (error) {
      this.journal.finishOperation(operation.operationId, "failed", canonicalJSON({ dispatch: "not_started" }));
      throw error;
    }
    try {
      const result = await execute();
      // The fixed writer may have durably committed before a revoke microtask
      // hands control back from its native wrapper. Preserve that as unknown.
      if (operation.executionBackend === "windows-team-fixed-write/v1" || operation.executionBackend === "windows-team-visual-composition/v1" || operation.executionBackend === "windows-team-runtime-page-capture/v1" || operation.executionBackend === "windows-team-command-test/v1" || operation.tool === "compare_image_pixels" || operation.tool === "collect_runtime_candidate") {
        try { this.check(operation); } catch { throw new TeamToolExecutionUnknown(summarize(result)); }
      }
      this.journal.finishOperation(operation.operationId, "completed", canonicalJSON(summarize(result)));
      return result;
    } catch (error) {
      // A thrown callback can follow a real side effect. It is not proof of rollback.
      this.journal.finishOperation(operation.operationId, "unknown", canonicalJSON({ dispatch: "may_have_started",
        ...(error instanceof TeamToolExecutionUnknown ? { result: error.result } : {}) }));
      throw error;
    }
  }

  /** Self admission is retriable before a durable measurement claim. Existing
   * ordinary/review dispatch retains run() and its conservative replay rule. */
  async runImageSelf<T>(operation: TeamToolOperation, admit: () => Promise<{ bindingSHA256: string }>, execute: () => Promise<T>, summarize: (result: T) => unknown): Promise<T> {
    this.check(operation);
    if (operation.tool !== "verify_image_assets" || operation.effect !== "read" || (operation.args as any)?.mode !== "self"
      || !this.journal.prepareImageSelfOperation || !this.journal.claimImageSelfOperation) deny("self execution journal is unavailable");
    const input = canonicalJSON(operation);
    this.journal.prepareImageSelfOperation!(operation.operationId, operation.executionId, input);
    // Network/ACK failures leave prepared+never_started intact. No handler ran.
    const admission = await admit(); this.check(operation);
    this.journal.claimImageSelfOperation!(operation.operationId, input, admission.bindingSHA256);
    try {
      const result = await execute();
      // The native handler's last check can precede a revoke microtask while
      // its promise returns. Only current authority may finalize self facts.
      this.check(operation);
      this.journal.finishOperation(operation.operationId, "completed", canonicalJSON(summarize(result)));
      return result;
    } catch (error) {
      this.journal.finishOperation(operation.operationId, "unknown", canonicalJSON({ dispatch: "may_have_started",
        ...(error instanceof TeamToolExecutionUnknown ? { result: error.result } : {}) }));
      throw error;
    }
  }

  private check(operation: TeamToolOperation): void {
    const authority = this.currentAuthority(operation.executionId);
    if (!authority || authority.frozen || !authority.executionBoundaryVerified || this.journal.authRevoked(operation.authGeneration)
      || !Number.isFinite(authority.expiresAtMs) || authority.expiresAtMs <= this.now()) deny("execution authorization is unavailable");
    for (const key of ["ownerScope", "authGeneration", "executionId", "workspaceEpoch", "grantId", "grantRevision", "assignmentRevision"] as const) {
      if (!operation[key] || authority[key] !== operation[key]) deny("execution authorization identity changed");
    }
    if (operation.effect === "unknown" || !authority.allowedEffects.includes(operation.effect)
      || !authority.allowedTools.includes(operation.tool)) deny("tool or effect is outside the grant");
    if (operation.tool === "write_stdin" || operation.processHandle !== undefined) {
      if (!authority.stdinBoundaryVerified || !operation.processHandle || !authority.allowedProcessHandles.includes(operation.processHandle)) deny("process continuation is outside the grant");
    }
    if (operation.effect === "write") {
      this.assertPhysicalWriteOwnership();
      if (operation.canonicalPaths.length === 0 || operation.canonicalPaths.some((path) => !isAbsolute(path)
        || !authority.canonicalWriteRoots.some((root) => isWithin(root, path)))) deny("write path is outside the physical grant");
    }
  }
}

function isWithin(root: string, path: string): boolean {
  if (!isAbsolute(root)) return false;
  const suffix = relative(root, path);
  return suffix === "" || (!isAbsolute(suffix) && suffix !== ".." && !suffix.startsWith("..\\") && !suffix.startsWith("../"));
}
function deny(reason: string): never { throw new TeamContextError("team_tool_permission_denied", reason, 403); }
