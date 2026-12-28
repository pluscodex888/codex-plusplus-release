import { TeamNativeVisualComposition, TeamVisualCompositionPolicy, TEAM_VISUAL_COMPOSITION_TOOL, teamVisualCompositionAvailable } from "./team-native-visual-composition";
import { compositionArgs, COMPOSITION_PRIMITIVE, type TeamCompositionExecution } from "./team-visual-composition-contract";
import { realpathSync, existsSync, lstatSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { dirname, isAbsolute, join, relative, resolve } from "node:path";
import type { OwnedTeamAppServer } from "./team-owned-app-server";
import { readTeamProjectFile } from "./team-project-file-reader";
import type { TeamDynamicTool } from "./team-owned-provider";
import type { OwnedTeamToolCall, OwnedTeamToolResult } from "./team-owned-tool-dispatcher";
import { TeamToolExecutionUnknown, type TeamToolAuthority, type TeamToolOperation } from "./team-pre-tool-gate";
import { TeamNativeDirectoryBroker, teamDirectoryBrokerAvailable, TEAM_DIRECTORY_BROKER } from "./team-native-directory-broker";
import { TeamNativeImageTools, availableTeamImageTools, parseTeamImageToolArgs, teamImageToolPath } from "./team-native-image-tools";
import type { PhysicalWorkspace } from "./team-workspace-lock";
import { TeamImageVerificationPolicy, TeamNativeImageVerification, parseImageVerificationArgs, TEAM_IMAGE_VERIFICATION_TOOL, teamImageVerificationAvailable } from "./team-native-image-verification";
import { TeamNativeImageSelfVerification } from "./team-native-image-self";
import { parseTeamImageSelfArgs } from "./team-image-self-journal";
import { imageSelfDispatcherContext, type TeamImageSelfDispatcherOptions } from "./team-image-self-dispatcher";
import type { TeamModelGrant } from "./team-owned-provider";
import { TEAM_TASK_FILE_TOOL } from "./team-task-file-capability";
import { parseTeamTaskFileArgs, taskFileInvalid } from "./team-task-file-contract";
import { measureTeamTaskFiles } from "./team-task-file-measurement";
import { taskFileDispatcherContext, type TeamTaskFileDispatcherOptions } from "./team-task-file-dispatcher";
import { TeamNativeFixedWrite, teamFixedWriteAvailable } from "./team-native-fixed-write";
import { TeamNativeVisualPixels, TeamVisualPixelPolicy, TEAM_VISUAL_PIXEL_TOOL, teamVisualPixelsAvailable } from "./team-native-visual-pixels";
import { pixelArgs } from "./team-visual-pixels-contract";
import { TeamNativeRuntimeCandidate, TeamRuntimeCandidatePolicy, TEAM_RUNTIME_CANDIDATE_TOOL, teamRuntimeCandidateAvailable } from "./team-native-runtime-candidate";
import { candidateArgs, RUNTIME_CANDIDATE_PRIMITIVE, type TeamRuntimeCandidateAdmission } from "./team-runtime-candidate-contract";
import { TEAM_DECOMPOSITION_TOOL, TeamDecompositionPolicy } from "./team-decomposition-baseline";
import { commandTestOperation, type TeamCommandTestPolicy } from "./team-command-test-dispatcher";
import { canonicalJSON } from "./team-context-protocol";
import { assertTeamCommandTestCapability, TEAM_COMMAND_TEST_TOOL, type TeamCommandTestCapability } from "./team-command-test-capability";
import { TeamNativeRuntimeCapture, TeamRuntimeCapturePolicy, TEAM_RUNTIME_CAPTURE_TOOL, teamRuntimeCaptureAvailable } from "./team-native-runtime-capture";
import { captureArgs, RUNTIME_CAPTURE_PRIMITIVE } from "./team-runtime-capture-contract";
import { parseTeamRuntimeCaptureSpec } from "./team-runtime-capture-documents";

/** The native declaration only offers modes present in this frozen bundle.
 * Exact mutually exclusive argument contracts are enforced before admission. */
export function teamOwnedVerificationTool(includeSelf: boolean, includeReview: boolean): TeamDynamicTool {
  if (!includeSelf) return TEAM_IMAGE_VERIFICATION_TOOL;
  return { ...TEAM_IMAGE_VERIFICATION_TOOL,
    description: "Read every PNG/JPEG asset against the server-frozen specification. For self-check use mode=self and policy_digest; omit submission_id."
      + (includeReview ? " For independent review use submission_id and omit mode/policy_digest." : " This task has no independent review binding.")
      + " Returns measurement facts, not semantic or project acceptance. No writes, shell, network or image generation.",
    inputSchema: { type: "object", properties: {
      spec_path: { type: "string" }, spec_sha256: { type: "string", pattern: "^[a-f0-9]{64}$" },
      mode: { type: "string", enum: ["self"] }, policy_digest: { type: "string", pattern: "^[a-f0-9]{64}$" },
      ...(includeReview ? { submission_id: { type: "string", pattern: "^[a-f0-9]{32}$" } } : {}),
    }, required: includeReview ? ["spec_path", "spec_sha256"] : ["mode", "spec_path", "spec_sha256", "policy_digest"], additionalProperties: false } };
}

export const TEAM_OWNED_TOOLS: readonly TeamDynamicTool[] = Object.freeze([
  TEAM_DECOMPOSITION_TOOL,
  { type: "function", name: "team_read_file", logicalName: "read_file", description: "Read a UTF-8 project file (up to 1 MiB). Paths are relative to the bound project.", inputSchema: { type: "object", properties: { path: { type: "string" } }, required: ["path"], additionalProperties: false } },
  { type: "function", name: "team_write_file", logicalName: "write_file", description: "Write a UTF-8 file within the exact granted project paths (up to 1 MiB).", inputSchema: { type: "object", properties: { path: { type: "string" }, content: { type: "string" } }, required: ["path", "content"], additionalProperties: false } },
  { type: "function", name: "team_create_directory", logicalName: "create_directory", description: "Create one new directory within the granted project paths. Parent must already exist; no implicit parent creation and no adoption of existing paths.", inputSchema: { type: "object", properties: { path: { type: "string" } }, required: ["path"], additionalProperties: false } },
  { type: "function", name: "team_exec_command", logicalName: "exec_command", description: "Run an argv vector under a verified filesystem and network boundary. Project writes require granted paths. Output is capped at 1 MiB per stream. Use absolute project paths; current directory is isolated scratch.", inputSchema: { type: "object", properties: { command: { type: "array", items: { type: "string" }, minItems: 1 }, timeout_ms: { type: "integer", minimum: 1, maximum: 120000 } }, required: ["command"], additionalProperties: false } },
]);
// Actual 0.155 unelevated commands can open raw network sockets. Fixed file
// helpers do not execute project code; arbitrary commands are not advertised
// until a separately tested enforcing backend replaces this native path.
export const TEAM_OWNED_VERIFIED_TOOLS=Object.freeze(TEAM_OWNED_TOOLS.filter(tool=>tool.logicalName!=="exec_command"));

const directoryPrimitive = "windows-handle-relative-directory/v1";
/** A legacy installed helper must not advertise a capability it cannot run. */
export function teamOwnedToolsForWorker(workerExecutable?: string, commandTest?: TeamCommandTestCapability): readonly TeamDynamicTool[] {
  if (commandTest) assertTeamCommandTestCapability(commandTest);
  let available = false;
  if (process.platform === "win32" && workerExecutable && isAbsolute(workerExecutable)) {
    try {
      const result = spawnSync(workerExecutable, ["--team-create-directory"], { input: '{"version":1,"action":"probe"}',
        encoding: "utf8", windowsHide: true, timeout: 2000, maxBuffer: 8192, shell: false });
      const fact = result.status === 0 && !result.error ? JSON.parse(result.stdout) : undefined;
      available = fact?.version === 1 && fact.primitive === directoryPrimitive && fact.state === "available";
    } catch { /* Unsupported helper: keep the previously verified tools. */ }
  }
  return [...TEAM_OWNED_VERIFIED_TOOLS.filter(tool => tool.logicalName !== "create_directory" || available), ...availableTeamImageTools(workerExecutable),
    ...(teamImageVerificationAvailable(workerExecutable) ? [TEAM_IMAGE_VERIFICATION_TOOL] : []), ...(teamVisualPixelsAvailable(workerExecutable) ? [TEAM_VISUAL_PIXEL_TOOL] : []), ...(teamVisualCompositionAvailable(workerExecutable) ? [TEAM_VISUAL_COMPOSITION_TOOL] : []), ...(teamRuntimeCandidateAvailable(workerExecutable) ? [TEAM_RUNTIME_CANDIDATE_TOOL] : []), ...(teamRuntimeCaptureAvailable(workerExecutable) ? [TEAM_RUNTIME_CAPTURE_TOOL] : []), ...(process.platform === "win32" ? [TEAM_TASK_FILE_TOOL] : []), ...(commandTest ? [TEAM_COMMAND_TEST_TOOL] : [])];
}

type DirectoryPlan = { path: string; rootIdentity: { volume: string; file: string }; operation?: TeamToolOperation };

export class TeamOwnedTools {
  private directoryPlans = new Map<string, DirectoryPlan>();
  private directoryBackends = new Map<string, "owned-sandbox" | typeof TEAM_DIRECTORY_BROKER>();
  private directoryBroker?: TeamNativeDirectoryBroker;
  private imageTools?: TeamNativeImageTools;
  private verification?: TeamNativeImageVerification;
  private pixels?: TeamNativeVisualPixels;
  private candidate?: TeamNativeRuntimeCandidate;
  private capture?: TeamNativeRuntimeCapture;
  private composition?: TeamNativeVisualComposition;
  private selfVerification?: TeamNativeImageSelfVerification;
  private fixedWriter?: TeamNativeFixedWrite;
  private fixedWriteAvailable?: boolean;
  private fixedWriteOperations = new Map<string, TeamToolOperation>();
  private imageOperations = new Map<string, TeamToolOperation>();
  constructor(private readonly root: string, private readonly currentAuthority: () => TeamToolAuthority,
    private readonly runtime: () => OwnedTeamAppServer, private readonly signal: AbortSignal, private readonly nodeExecutable: string,
    private readonly workerExecutable?: string, private readonly assertBrokerOperation?: (operation: TeamToolOperation) => void,
    private readonly imageOptions?: { physical: PhysicalWorkspace; proofDirectory: string; assertReplyBudget(callId: string, result: OwnedTeamToolResult): void; verificationPolicy?: TeamImageVerificationPolicy; pixelPolicy?: TeamVisualPixelPolicy; compositionPolicy?: TeamVisualCompositionPolicy; candidatePolicy?: TeamRuntimeCandidatePolicy; capturePolicy?: TeamRuntimeCapturePolicy;
      imageSelf?: { options: TeamImageSelfDispatcherOptions; grant: TeamModelGrant };
      taskFiles?: { options: TeamTaskFileDispatcherOptions; grant: TeamModelGrant }; decompositionPolicy?: TeamDecompositionPolicy; commandTestPolicy?: TeamCommandTestPolicy }) {
      if(!isAbsolute(nodeExecutable))throw new Error("team_node_executable_unavailable");
    }
  operation(call: OwnedTeamToolCall, key: string): TeamToolOperation {
    const authority = this.currentAuthority(), args = this.args(call);
    if (call.tool === "command_test_v1") {
      if (!this.imageOptions?.commandTestPolicy) throw Error("team_command_test_backend_unavailable");
      return commandTestOperation(this.imageOptions.commandTestPolicy, this.imageOptions.physical, { operationId: key, ownerScope: authority.ownerScope,
        authGeneration: authority.authGeneration, executionId: authority.executionId, workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId,
        grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision, tool: call.tool, effect: "read", canonicalPaths: [], args });
    }
    if (call.tool === "prepare_decomposition_baseline") {
      return { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
        workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
        tool: call.tool, effect: "read", canonicalPaths: [], args: call.args };
    }
    if (call.tool === "collect_runtime_candidate") {
      if (!this.imageOptions?.candidatePolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_runtime_candidate_backend_unavailable");
      const { binding: b } = this.imageOptions.candidatePolicy.select(args), manifest = JSON.parse(b.manifest.body);
      const operation: TeamToolOperation = { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
        workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
        tool: call.tool, effect: "read", executionBackend: RUNTIME_CANDIDATE_PRIMITIVE,
        canonicalPaths: [b.spec.path, b.manifest.path, ...manifest.resources.map((r: any) => r.path)].map(path => resolve(this.root, path)), args: candidateArgs(args) };
      this.imageOperations.set(this.directoryKey(call), operation); return operation;
    }
    if (call.tool === "capture_runtime_page") {
      if (!this.imageOptions?.capturePolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_runtime_page_capture_backend_unavailable");
      const { binding: b } = this.imageOptions.capturePolicy.select(args), spec = parseTeamRuntimeCaptureSpec(b.spec.body).document;
      const operation: TeamToolOperation = { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
        workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
        tool: call.tool, effect: "write", executionBackend: RUNTIME_CAPTURE_PRIMITIVE,
        canonicalPaths: [spec.output.png_path, spec.output.evidence_path].map(path => resolve(this.root, path)), args: captureArgs(args) };
      this.imageOperations.set(this.directoryKey(call), operation); return operation;
    }
    if (call.tool === "compose_image_assets") {
      if (!this.imageOptions?.compositionPolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_visual_composition_backend_unavailable");
      const { binding: b } = this.imageOptions.compositionPolicy.select(args);
      const operation: TeamToolOperation = { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
        workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
        tool: call.tool, effect: "write", executionBackend: COMPOSITION_PRIMITIVE, canonicalPaths: [resolve(this.root, b.output_path)], args: compositionArgs(args) };
      this.imageOperations.set(this.directoryKey(call), operation); return operation;
    }
    if (call.tool === "compare_image_pixels") {
      if (!this.imageOptions?.pixelPolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_visual_pixel_backend_unavailable");
      const { binding: b } = this.imageOptions.pixelPolicy.select(args);
      const operation: TeamToolOperation = { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
        workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
        tool: call.tool, effect: "read", canonicalPaths: [b.reference.path, b.actual.path].map(value => resolve(this.root, value)), args: pixelArgs(args) };
      this.imageOperations.set(this.directoryKey(call), operation); return operation;
    }
    if(call.tool==="verify_task_files"){
      if(!this.imageOptions?.taskFiles||!this.assertBrokerOperation)taskFileInvalid();const selected=this.imageOptions!.taskFiles!.options.policy.select(args);
      const operation:TeamToolOperation={operationId:key,ownerScope:authority.ownerScope,authGeneration:authority.authGeneration,executionId:authority.executionId,
        workspaceEpoch:authority.workspaceEpoch,grantId:authority.grantId,grantRevision:authority.grantRevision,assignmentRevision:authority.assignmentRevision,
        tool:call.tool,effect:"read",canonicalPaths:[selected.policy.spec.path,...selected.spec.files.map(f=>f.path)].map(p=>resolve(this.root,p)),args:call.args};
      this.imageOperations.set(this.directoryKey(call),operation);return operation;
    }
    let path: string | undefined;
    const image = call.tool === "inspect_image" || call.tool === "crop_image" || call.tool === "resize_image";
    const verification = call.tool === "verify_image_assets";
    const self = verification && args.mode === "self";
    if (verification && (!(self ? this.imageOptions?.imageSelf : this.imageOptions?.verificationPolicy) || !this.workerExecutable || !this.assertBrokerOperation)) throw new Error("team_image_verification_backend_unavailable");
    if (image) {
      if (!this.imageOptions || !this.workerExecutable || !this.assertBrokerOperation) throw new Error("team_image_backend_unavailable");
      path = resolve(this.root, teamImageToolPath(call.tool !== "inspect_image" ? args.output_path : args.path));
    }
    if (call.tool === "create_directory") {
      path = resolve(this.root, String(args.path));
      const identity = lstatSync(this.root, { bigint: true });
      if (!identity.isDirectory() || identity.isSymbolicLink() || identity.ino === 0n) throw new Error("team_directory_root_changed");
      const key = this.directoryKey(call), plan = { path: String(args.path), rootIdentity: { volume: String(identity.dev), file: String(identity.ino) } };
      const existing = this.directoryPlans.get(key);
      if (existing && (existing.path !== plan.path || JSON.stringify(existing.rootIdentity) !== JSON.stringify(plan.rootIdentity))) throw new Error("team_directory_plan_changed");
      this.directoryPlans.set(key, plan);
      if (!this.directoryBackends.has(key)) {
        const missingExactRoot = !lstatSync(path, { throwIfNoEntry: false }) && authority.canonicalWriteRoots.some(root => relative(root, path!) === "")
          && !authority.canonicalWriteRoots.some(root => { const suffix = relative(root, dirname(path!)); return suffix === "" || (!isAbsolute(suffix) && suffix !== ".." && !suffix.startsWith("..\\") && !suffix.startsWith("../")); });
        const useBroker = Boolean(missingExactRoot && this.assertBrokerOperation);
        if (useBroker && (!this.workerExecutable || !teamDirectoryBrokerAvailable(this.workerExecutable))) throw new Error("team_directory_broker_unavailable");
        this.directoryBackends.set(key, useBroker ? TEAM_DIRECTORY_BROKER : "owned-sandbox");
      }
    }
    const selected = verification && !self ? this.imageOptions!.verificationPolicy!.select(args) : undefined;
    const selectedSelf = self ? this.imageOptions!.imageSelf!.options.policy.select(args) : undefined;
    const verificationPaths = selectedSelf ? [selectedSelf.policy.spec.path, ...selectedSelf.spec.asset_list.map((a: any) => a.path)]
      : selected ? [selected.binding.spec.path, ...selected.spec.asset_list.map((a: any) => a.path)] : undefined;
    const paths = verificationPaths ? verificationPaths.map(value => resolve(this.root, value))
      : call.tool === "exec_command" ? [...authority.canonicalWriteRoots] : [path ?? this.projectPath(args.path)];
    const effect = verification || call.tool === "read_file" || call.tool === "inspect_image" || (call.tool === "exec_command" && !paths.length) ? "read" : "write";
    const operation: TeamToolOperation = { operationId: key, ownerScope: authority.ownerScope, authGeneration: authority.authGeneration, executionId: authority.executionId,
      workspaceEpoch: authority.workspaceEpoch, grantId: authority.grantId, grantRevision: authority.grantRevision, assignmentRevision: authority.assignmentRevision,
      tool: call.tool, effect, canonicalPaths: paths, args: call.args,
      ...(call.tool === "create_directory" ? { executionBackend: this.directoryBackends.get(this.directoryKey(call)) } : {}) };
    if (call.tool === "create_directory") this.directoryPlans.get(this.directoryKey(call))!.operation = operation;
    if (call.tool === "write_file" && this.imageOptions && this.assertBrokerOperation
      && (this.fixedWriteAvailable ??= teamFixedWriteAvailable(this.workerExecutable))) {
      operation.executionBackend = "windows-team-fixed-write/v1";
      this.fixedWriteOperations.set(this.directoryKey(call), operation);
    }
    if (image || verification) this.imageOperations.set(this.directoryKey(call), operation);
    return operation;
  }
  async execute(call: OwnedTeamToolCall, execution?: TeamCompositionExecution, candidateAdmission?: TeamRuntimeCandidateAdmission): Promise<OwnedTeamToolResult> {
    const args = this.args(call), authority = { ...this.currentAuthority() };
    if (call.tool === "capture_runtime_page") {
      const operation = this.imageOperations.get(this.directoryKey(call)); this.imageOperations.delete(this.directoryKey(call));
      if (!operation || !execution || !this.imageOptions?.capturePolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_runtime_page_capture_operation_missing");
      this.capture ??= new TeamNativeRuntimeCapture(this.workerExecutable, this.imageOptions.physical, this.imageOptions.proofDirectory);
      return this.capture.execute(this.imageOptions.capturePolicy.select(args), args, operation.operationId, execution, authority.canonicalWriteRoots, this.signal,
        () => this.assertBrokerOperation!(operation), result => this.imageOptions!.assertReplyBudget(call.callId, result), authority.expiresAtMs);
    }
    if (call.tool === "prepare_decomposition_baseline") {
      if (this.signal.aborted || authority.frozen || authority.expiresAtMs <= Date.now()) throw Error("team_role_grant_expired");
      return { success: true, contentItems: [{ type: "inputText", text: JSON.stringify(this.imageOptions!.decompositionPolicy!.prepare(args)) }] };
    }
    if (call.tool === "collect_runtime_candidate") {
      const operation = this.imageOperations.get(this.directoryKey(call)); this.imageOperations.delete(this.directoryKey(call));
      if (!operation || !candidateAdmission || candidateAdmission.grant_id !== authority.grantId || !this.imageOptions?.candidatePolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_runtime_candidate_operation_missing");
      this.candidate ??= new TeamNativeRuntimeCandidate(this.workerExecutable, this.imageOptions.physical);
      return this.candidate.execute(this.imageOptions.candidatePolicy.select(args), args, operation.operationId, candidateAdmission,
        this.signal, () => this.assertBrokerOperation!(operation), authority.expiresAtMs);
    }
    if (call.tool === "compose_image_assets") {
      const operation = this.imageOperations.get(this.directoryKey(call));
      if (!operation || !execution || !this.imageOptions?.compositionPolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_visual_composition_operation_missing");
      this.imageOperations.delete(this.directoryKey(call));
      this.composition ??= new TeamNativeVisualComposition(this.workerExecutable, this.imageOptions.physical, this.imageOptions.proofDirectory);
      return this.composition.execute(this.imageOptions.compositionPolicy.select(args), args, operation.operationId, execution, authority.canonicalWriteRoots, this.signal,
        () => this.assertBrokerOperation!(operation), result => this.imageOptions!.assertReplyBudget(call.callId, result), authority.expiresAtMs);
    }
    if (call.tool === "compare_image_pixels") {
      const operation = this.imageOperations.get(this.directoryKey(call)); this.imageOperations.delete(this.directoryKey(call));
      if (!operation || !this.imageOptions?.pixelPolicy || !this.workerExecutable || !this.assertBrokerOperation) throw Error("team_visual_pixel_operation_missing");
      this.pixels ??= new TeamNativeVisualPixels(this.workerExecutable, this.imageOptions.physical);
      return this.pixels.execute(this.imageOptions.pixelPolicy.select(args), args, operation.operationId, this.signal, () => this.assertBrokerOperation!(operation), authority.expiresAtMs);
    }
    if (call.tool === "write_file" && this.fixedWriteOperations.has(this.directoryKey(call))) {
      const operation = this.fixedWriteOperations.get(this.directoryKey(call))!; this.fixedWriteOperations.delete(this.directoryKey(call));
      if (!this.imageOptions || !this.workerExecutable || !this.assertBrokerOperation) throw new Error("team_fixed_write_unavailable");
      this.fixedWriter ??= new TeamNativeFixedWrite(this.workerExecutable, this.imageOptions.physical, join(this.imageOptions.proofDirectory, "fixed-writes"));
      return this.fixedWriter.execute(args, operation.operationId, authority.canonicalWriteRoots, this.signal, () => this.assertBrokerOperation!(operation), authority.expiresAtMs);
    }
    if(call.tool==="verify_task_files"){
      const operation=this.imageOperations.get(this.directoryKey(call)),file=this.imageOptions?.taskFiles;
      if(!operation||!file||!this.assertBrokerOperation)taskFileInvalid();this.imageOperations.delete(this.directoryKey(call));
      const context=taskFileDispatcherContext(file!.options,file!.grant,operation!.operationId,args),admission=file!.options.journal.admission(context);
      if(!admission)taskFileInvalid();
      const facts=measureTeamTaskFiles({physical:this.imageOptions!.physical,selected:file!.options.policy.select(args),admission:admission!,signal:this.signal,
        assertAuthority:()=>this.assertBrokerOperation!(operation!)});
      const result:OwnedTeamToolResult={success:true,operationFacts:facts,contentItems:[{type:"inputText",text:JSON.stringify({operation_id:facts.operation_id,status:facts.status,checks:facts.checks})}]};
      // This bounded text-only, read-only result is checked by the ordinary
      // full-history budget. Image reservations freeze a native reply before
      // ACK and would conflict with the reconciliation error on a lost ACK.
      return result;
    }
    if (call.tool === "create_directory") return this.createDirectory(call, authority);
    if (call.tool === "verify_image_assets") {
      const operation = this.imageOperations.get(this.directoryKey(call));
      if (args.mode === "self") {
        const self = this.imageOptions?.imageSelf;
        if (!operation || !self || !this.workerExecutable || !this.assertBrokerOperation) throw new Error("team_image_self_operation_missing");
        this.imageOperations.delete(this.directoryKey(call));
        const context = imageSelfDispatcherContext(self.options, self.grant, operation.operationId, args);
        this.selfVerification ??= new TeamNativeImageSelfVerification(this.workerExecutable, this.imageOptions!.physical, self.options.journal);
        return this.selfVerification.execute(self.options.policy.select(args), args, context, this.signal,
          () => this.assertBrokerOperation!(operation), authority.expiresAtMs);
      }
      if (!operation || !this.imageOptions?.verificationPolicy || !this.workerExecutable || !this.assertBrokerOperation) throw new Error("team_image_verification_operation_missing");
      this.imageOperations.delete(this.directoryKey(call));
      this.verification ??= new TeamNativeImageVerification(this.workerExecutable, this.imageOptions.physical);
      return this.verification.execute(this.imageOptions.verificationPolicy.select(args), args, operation.operationId, this.signal,
        () => this.assertBrokerOperation!(operation), authority.expiresAtMs);
    }
    if (call.tool === "inspect_image" || call.tool === "crop_image" || call.tool === "resize_image") {
      const operation = this.imageOperations.get(this.directoryKey(call));
      if (!operation || !this.imageOptions || !this.workerExecutable || !this.assertBrokerOperation) throw new Error("team_image_operation_missing");
      this.imageOperations.delete(this.directoryKey(call));
      this.imageTools ??= new TeamNativeImageTools(this.workerExecutable, this.imageOptions.physical, this.imageOptions.proofDirectory);
      return this.imageTools.execute(call.tool, args, operation.operationId, authority.canonicalWriteRoots, this.signal,
        () => this.assertBrokerOperation!(operation), result => this.imageOptions!.assertReplyBudget(call.callId, result), authority.expiresAtMs);
    }
    let command: string[], artifactPath: string | undefined;
    if (call.tool === "exec_command") command = args.command as string[];
    else {
      const path = this.projectPath(args.path);
      artifactPath = relative(this.root,path).replace(/\\/g,"/");
      const payload = Buffer.from(JSON.stringify({ path, content: args.content }), "utf8").toString("base64");
      const read = "const fs=require('node:fs'),crypto=require('node:crypto');const v=JSON.parse(Buffer.from(process.argv[1],'base64').toString('utf8'));";
      const action = "const data=Buffer.from(v.content,'utf8'),fd=fs.openSync(v.path,'w+');try{fs.writeFileSync(fd,data);fs.fsyncSync(fd);const actual=Buffer.alloc(data.length),count=fs.readSync(fd,actual,0,actual.length,0);if(count!==data.length||!actual.equals(data))throw Error('team_file_verification_failed');process.stdout.write(JSON.stringify({digest:crypto.createHash('sha256').update(actual).digest('hex')}));}finally{fs.closeSync(fd)}";
      command = [this.nodeExecutable, "-e", read + action, payload];
    }
    const response = call.tool === "read_file"
      ? await readTeamProjectFile({ path: this.projectPath(args.path), nodeExecutable: this.nodeExecutable, signal: this.signal,
        execute: (argv, timeout) => this.runtime().executeSandboxCommand(argv, [], timeout, this.signal),
        assertActive: () => {
          const current = this.currentAuthority();
          if (current.frozen || current.expiresAtMs <= Date.now() || !current.allowedTools.includes("read_file") || !current.allowedEffects.includes("read")
            || ["ownerScope", "authGeneration", "executionId", "workspaceEpoch", "grantId", "grantRevision", "assignmentRevision"].some(
              key => current[key as keyof TeamToolAuthority] !== authority[key as keyof TeamToolAuthority])) throw Error("team_tool_permission_denied");
        } })
      : await this.runtime().executeSandboxCommand(command, authority.canonicalWriteRoots, Number(args.timeout_ms ?? 30_000), this.signal);
    const result:OwnedTeamToolResult={ success: response.exitCode === 0, contentItems: [{ type: "inputText", text: JSON.stringify(response) }], ...(Number.isInteger(response.exitCode)?{exit_code:Number(response.exitCode)}:{}) };
    if(result.success&&artifactPath){
      const fact=JSON.parse(String(response.stdout));
      if(!fact||typeof fact.digest!=="string"||!/^[a-f0-9]{64}$/.test(fact.digest))throw new Error("team_artifact_fact_invalid");
      result.artifacts=[{path:artifactPath,digest:fact.digest,state:"completed"}];
    }
    return result;
  }
  private args(call: OwnedTeamToolCall): Record<string, unknown> {
    if (call.tool === "command_test_v1") {
      if (!this.imageOptions?.commandTestPolicy) throw Error("team_command_test_backend_unavailable");
      return this.imageOptions.commandTestPolicy.select(canonicalJSON(call.args));
    }
    if (call.tool === "prepare_decomposition_baseline") {
      if (!this.imageOptions?.decompositionPolicy) throw Error("team_decomposition_prepare_unavailable");
      this.imageOptions.decompositionPolicy.prepare(call.args);
      return call.args as Record<string, unknown>;
    }
    if (call.tool === "compose_image_assets") return compositionArgs(call.args);
    if (call.tool === "capture_runtime_page") return captureArgs(call.args);
    if (call.tool === "compare_image_pixels") return pixelArgs(call.args);
    if (call.tool === "collect_runtime_candidate") return candidateArgs(call.args);
    if(call.tool==="verify_task_files")return {...parseTeamTaskFileArgs(call.args)};
    if (call.tool === "verify_image_assets") {
      return call.args && typeof call.args === "object" && !Array.isArray(call.args) && (call.args as Record<string, unknown>).mode === "self"
        ? { ...parseTeamImageSelfArgs(call.args) } : parseImageVerificationArgs(call.args);
    }
    if (call.tool === "inspect_image" || call.tool === "crop_image" || call.tool === "resize_image") return parseTeamImageToolArgs(call.tool, call.args);
    const args = call.args;
    if (!args || typeof args !== "object" || Array.isArray(args)) throw new Error("team_tool_arguments_invalid");
    const value = args as Record<string, unknown>;
    const keys = call.tool === "read_file" || call.tool === "create_directory" ? ["path"] : call.tool === "write_file" ? ["path", "content"] : call.tool === "exec_command" ? ["command", "timeout_ms"] : [];
    if (!keys.length || Object.keys(value).some(key => !keys.includes(key))) throw new Error("team_tool_arguments_invalid");
    if (call.tool === "exec_command") {
      if (!Array.isArray(value.command) || !value.command.length || value.command.some(item => typeof item !== "string" || item.includes("\0"))) throw new Error("team_tool_arguments_invalid");
      if (value.timeout_ms !== undefined && (!Number.isInteger(value.timeout_ms) || Number(value.timeout_ms) < 1 || Number(value.timeout_ms) > 120_000)) throw new Error("team_tool_arguments_invalid");
      throw new Error("team_network_isolation_unavailable");
    } else if (call.tool === "write_file" && (typeof value.content !== "string" || Buffer.byteLength(value.content) > 1024 * 1024)) throw new Error("team_tool_arguments_invalid");
    else if (call.tool === "create_directory") this.directoryPath(value.path);
    return value;
  }
  private directoryKey(call: OwnedTeamToolCall): string { return JSON.stringify([call.threadId, call.turnId, call.callId]); }
  async stopNativeFileBrokers(): Promise<void> { await Promise.all([this.capture?.stop(), this.candidate?.stop(), this.composition?.stop(), this.directoryBroker?.stop(), this.imageTools?.stop(), this.verification?.stop(), this.pixels?.stop(), this.selfVerification?.stop(), this.fixedWriter?.stop()]); }
  private directoryPath(value: unknown): void {
    if (typeof value !== "string" || !value || Buffer.byteLength(value) > 4096 || isAbsolute(value) || /[\\:\0*?<>|"\uD800-\uDFFF]/u.test(value)
      || value.split("/").some(part => !part || part === "." || part === ".." || /[. ]$/.test(part) || /^(?:\.git|\.aiopentool)$/i.test(part)
        || /^\.team-new-/i.test(part) || /^(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\.|$)/i.test(part))) throw new Error("team_project_path_invalid");
  }
  private async createDirectory(call: OwnedTeamToolCall, authority: TeamToolAuthority): Promise<OwnedTeamToolResult> {
    const key = this.directoryKey(call), plan = this.directoryPlans.get(key);
    if (!plan || plan.path !== (call.args as Record<string, unknown>).path) throw new Error("team_directory_plan_missing");
    this.directoryPlans.delete(key);
    if (!this.workerExecutable || !isAbsolute(this.workerExecutable)) throw new Error("team_directory_backend_unavailable");
    const command = { version: 1 as const, action: "create_directory" as const, root: this.root,
      path: plan.path, write_roots: authority.canonicalWriteRoots, root_identity: plan.rootIdentity };
    const payload = Buffer.from(JSON.stringify(command), "utf8").toString("base64");
    // command/exec does not provide stdin. This fixed helper mode accepts only
    // bounded paths/identity; no token, executable, shell or arbitrary argv.
    let response: Record<string, unknown>;
    if (plan.operation?.executionBackend === TEAM_DIRECTORY_BROKER) {
      if (!this.assertBrokerOperation) throw new Error("team_directory_broker_unavailable");
      this.directoryBroker ??= new TeamNativeDirectoryBroker(this.workerExecutable);
      response = await this.directoryBroker.execute({ version: 1, operation_key: plan.operation.operationId, expires_at_ms: authority.expiresAtMs, command },
        this.signal, () => this.assertBrokerOperation!(plan.operation!));
    } else response = await this.runtime().executeSandboxCommand([this.workerExecutable, "--team-create-directory-base64", payload], authority.canonicalWriteRoots, 30_000, this.signal);
    const result: OwnedTeamToolResult = { success: false, contentItems: [{ type: "inputText", text: JSON.stringify(response) }],
      ...(Number.isInteger(response.exitCode) ? { exit_code: Number(response.exitCode) } : {}) };
    let fact: Record<string, any>;
    try { fact = JSON.parse(String(response.stdout)); } catch { throw new TeamToolExecutionUnknown(result); }
    if (!fact || typeof fact !== "object" || response.exitCode !== 0 || fact.version !== 1 || fact.primitive !== directoryPrimitive || fact.creation?.path !== plan.path
      || fact.creation.kind !== "directory") throw new TeamToolExecutionUnknown(result);
    if (fact.state === "failed" && fact.creation.created === false && typeof fact.error_code === "string") return result;
    if (fact.state !== "completed" || fact.creation.created !== true || fact.error_code !== undefined
      || !/^\d+$/.test(fact.creation.identity?.volume) || !/^[1-9]\d*$/.test(fact.creation.identity?.file)) throw new TeamToolExecutionUnknown(result);
    result.success = true;
    return result;
  }
  private projectPath(value: unknown): string {
    if (typeof value !== "string" || !value || isAbsolute(value) || value.includes("\0") || value.includes(":")) throw new Error("team_project_path_invalid");
    const full = resolve(this.root, value); let ancestor = full;
    while (!existsSync(ancestor)) { const next = dirname(ancestor); if (next === ancestor) throw new Error("team_project_path_invalid"); ancestor = next; }
    const canonical = resolve(realpathSync.native(ancestor), relative(ancestor, full));
    const suffix = relative(this.root, canonical);
    if (!suffix || isAbsolute(suffix) || suffix === ".." || suffix.startsWith("..\\") || suffix.startsWith("../") || /^\.aiopentool(?:[\\/]|$)/i.test(suffix)) throw new Error("team_project_path_invalid");
    return canonical;
  }
}
