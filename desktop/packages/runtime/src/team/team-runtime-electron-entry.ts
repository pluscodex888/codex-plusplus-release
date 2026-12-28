import { createReadStream, createWriteStream, lstatSync, mkdirSync, realpathSync } from "node:fs";
import { win32 as path } from "node:path";
import type { Readable, Writable } from "node:stream";
import type { App } from "electron";

const STATE_NAMES = ["userData", "sessionData", "crashDumps", "logs"] as const;
const UNSAFE_SWITCHES = ["no-sandbox", "disable-gpu-sandbox", "disable-setuid-sandbox", "no-zygote", "single-process",
  "in-process-gpu", "remote-debugging-port", "remote-debugging-pipe", "disable-web-security", "ignore-certificate-errors"];

/** Native-only assembly seam for a dedicated child process. These are local
 * dependencies, never tool arguments or an environment-registration protocol. */
export interface TeamRuntimeElectronEntryPorts {
  readonly process: {
    readonly platform: string; readonly type?: string; readonly electronVersion?: string;
    readonly argv: readonly string[]; readonly execArgv: readonly string[];
    readonly executable: string; readonly entryFile: string; readonly workingDirectory: string;
  };
  readonly app: Pick<App, "isReady" | "setPath" | "enableSandbox" | "disableHardwareAcceleration" | "whenReady" | "on" | "removeListener" | "exit" | "commandLine">;
  readonly files: {
    lstat(directory: string): { isDirectory(): boolean; isSymbolicLink(): boolean };
    realpath(directory: string): string;
    mkdir(directory: string): void;
  };
  openPipe(): { input: Readable; output: Writable };
  runHost(input: Readable, output: Writable): Promise<void>;
  reportFailure(error: unknown): void;
  traceStage?(stage: string): void;
}

function fail(reason: string): never { throw Error("team_runtime_electron_entry_" + reason); }
function samePath(a: string, b: string): boolean { return a.toLowerCase() === b.toLowerCase(); }
function canonicalPath(value: string): boolean {
  return typeof value === "string" && /^[A-Za-z]:\\/.test(value) && path.normalize(value) === value
    && value.length < 240 && !/[\x00-\x1f<>"|?*]/.test(value)
    && value.slice(3).split("\\").every(part => !!part && !part.includes(":") && !/[. ]$/.test(part)
      && !/^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)/i.test(part));
}

/** Electron's default-app loader can require the command-line entry without
 * setting Node's require.main to that module. An imported leaf still has a
 * different argv[1], so it must not initialize the caller's Electron app. */
export function isTeamRuntimeElectronDirectEntry(nodeMain: boolean, type: string | undefined, version: string | undefined,
  argument: string | undefined, entryFile: string): boolean {
  return nodeMain || type === "browser" && !!version && typeof argument === "string"
    && canonicalPath(argument) && canonicalPath(entryFile) && samePath(argument, entryFile);
}

/** The future released-resource provider selects/pins this compiled entry and
 * its Electron executable; the existing native owner supplies exactly one
 * private operation directory. A path check is not release or ACL authority.
 * This entry neither registers a factory nor advertises capture availability. */
export async function runTeamRuntimeElectronEntry(ports: TeamRuntimeElectronEntryPorts): Promise<void> {
  const p = ports.process, app = ports.app;
  ports.traceStage?.("validate_entry");
  // Refuse use inside an already-running client before changing any app state.
  if (p.platform !== "win32" || p.type !== "browser" || !p.electronVersion || app.isReady()) fail("dedicated_process_required");
  if (p.argv.length !== 3 || p.execArgv.length || !canonicalPath(p.executable) || !canonicalPath(p.entryFile)
    || !samePath(p.argv[0], p.executable) || !samePath(p.argv[1], p.entryFile)
    || UNSAFE_SWITCHES.some(name => app.commandLine.hasSwitch(name))) fail("arguments");
  const scratch = p.argv[2];
  // The existing native owner supplies the same private directory as both the
  // process cwd and its sole argument. No tool/env value chooses an authority
  // root here. The released provider still owns approval, allocation and ACLs.
  if (!canonicalPath(scratch) || !canonicalPath(p.workingDirectory) || !samePath(scratch, p.workingDirectory)) fail("scratch_path");
  // Validate each existing component from the local volume root before any
  // creation. Reparse/alias checks do not replace the owner's private ACLs.
  const root = path.parse(scratch).root, relative = path.relative(root, scratch);
  let current = root;
  for (const part of ["", ...relative.split("\\")]) {
    if (part) current = path.join(current, part);
    const stat = ports.files.lstat(current);
    if (!stat.isDirectory() || stat.isSymbolicLink() || !samePath(ports.files.realpath(current), current)) fail("scratch_identity");
  }
  let input: Readable | undefined, listening = false, exitCode = 1;
  const keepAlive = () => {}; // Wait for the original host's closed receipt.
  try {
    ports.traceStage?.("prepare_private_state");
    app.enableSandbox(); // Dedicated host only; before any renderer or app-ready.
    const paths = STATE_NAMES.map(name => [name, path.join(scratch, name)] as const);
    // Non-recursive, exclusive creation: never reuse cookies, an existing
    // session, or a leftover crash/log directory. Failed state is retained.
    for (const [, directory] of paths) ports.files.mkdir(directory);
    for (const [name, directory] of paths) app.setPath(name, directory);
    app.disableHardwareAcceleration(); // Only this dedicated software host.
    app.on("window-all-closed", keepAlive); listening = true;
    ports.traceStage?.("waiting_app_ready");
    await app.whenReady();
    ports.traceStage?.("app_ready");
    const pipe = ports.openPipe(); input = pipe.input;
    ports.traceStage?.("pipe_open");
    await ports.runHost(pipe.input, pipe.output);
    ports.traceStage?.("host_closed");
    exitCode = 0; // Host resolves only after its actual closed receipt frame.
  } catch (error) {
    try { ports.reportFailure(error); } catch { /* A diagnostic failure is still exit 1. */ }
  } finally {
    const finish = (action: () => void) => {
      try { action(); } catch (error) {
        exitCode = 1;
        try { ports.reportFailure(error); } catch { /* Still terminate this child. */ }
      }
    };
    finish(() => { input?.pause(); });
    finish(() => { if (listening) app.removeListener("window-all-closed", keepAlive); });
    app.exit(exitCode);
  }
}

// CommonJS entry only. Importing the leaf into a test or another module neither
// imports Electron nor changes the current user's app/GPU configuration.
if (isTeamRuntimeElectronDirectEntry(require.main === module, process.type, process.versions.electron, process.argv[1], __filename)) {
  const report = (error: unknown) => {
    const text = error instanceof Error ? error.stack ?? error.message : String(error);
    process.stderr.write(text.slice(0, 8192) + "\n");
  };
  let app: App | undefined;
  try {
    if (process.platform !== "win32" || process.type !== "browser" || !process.versions.electron) fail("dedicated_process_required");
    app = (require("electron") as typeof import("electron")).app;
    const ownedApp = app;
    void runTeamRuntimeElectronEntry({
      process: { platform: process.platform, type: process.type, electronVersion: process.versions.electron,
        argv: [...process.argv], execArgv: [...process.execArgv], executable: process.execPath, entryFile: __filename, workingDirectory: process.cwd() },
      app: ownedApp, files: { lstat: lstatSync, realpath: realpathSync.native, mkdir: directory => mkdirSync(directory) },
      // Electron replaces Windows process.stdin with a fake EOF stream. Use
      // the exact fd 0/1 inherited by the original native pipe/Job owner.
      openPipe: () => ({ input: createReadStream("", { fd: 0, autoClose: false, highWaterMark: 65536 }),
        output: createWriteStream("", { fd: 1, autoClose: false }) }),
      runHost: (input, output) => {
        let observations = 0;
        return (require("./team-runtime-electron-host") as typeof import("./team-runtime-electron-host")).runTeamRuntimeElectronHost(input, output,
          (_kind, method, details) => {
            // Bounded protocol diagnostics, never URLs, page bodies or credentials.
            if (method === "Network.responseReceived" && details && observations++ < 128)
              process.stderr.write("team_runtime_response:" + JSON.stringify(details) + "\n");
          });
      },
      reportFailure: report,
      traceStage: stage => { process.stderr.write("team_runtime_entry:" + stage + "\n"); },
    }).catch(error => { try { report(error); } finally { ownedApp.exit(1); } });
  } catch (error) {
    try { report(error); } finally { if (app) app.exit(1); else process.exitCode = 1; }
  }
}
