import { strict as assert } from "node:assert";
import { EventEmitter } from "node:events";
import { lstatSync, mkdirSync, mkdtempSync, realpathSync } from "node:fs";
import { win32 as path } from "node:path";
import { PassThrough } from "node:stream";
import { test } from "node:test";
import { isTeamRuntimeElectronDirectEntry, runTeamRuntimeElectronEntry, type TeamRuntimeElectronEntryPorts } from "./team-runtime-electron-entry";

test("Electron default-app direct entry is distinct from an imported leaf", () => {
  const entry = "D:\\team-scratch\\owned\\host.cjs";
  assert.equal(isTeamRuntimeElectronDirectEntry(false, "browser", "42.11.11", entry, entry), true);
  assert.equal(isTeamRuntimeElectronDirectEntry(false, "browser", "42.11.11", entry.toUpperCase(), entry), true);
  for (const [type, version, arg] of [["browser", "42.11.11", "D:\\team-scratch\\other.cjs"], ["renderer", "42.11.11", entry],
    ["browser", undefined, entry], [undefined, undefined, entry], ["browser", "42.11.11", "host.cjs"], ["browser", "42.11.11", undefined]]) {
    assert.equal(isTeamRuntimeElectronDirectEntry(false, type, version, arg, entry), false);
  }
  assert.equal(isTeamRuntimeElectronDirectEntry(true, undefined, undefined, entry, entry), true);
});

const scratch = "D:\\team-scratch\\team-entry-test\\operation";
function fixture() {
  const events: string[] = [], failures: unknown[] = [], exits: number[] = [], input = new PassThrough(), output = new PassThrough();
  const p = { platform: "win32", type: "browser", electronVersion: "42.11.11", execArgv: [] as string[],
    executable: "D:\\team-scratch\\electron\\electron.exe", entryFile: "D:\\team-scratch\\runner\\entry.cjs", workingDirectory: scratch, argv: [] as string[] };
  p.argv = [p.executable, p.entryFile, scratch];
  const state = { ready: false, switch: "", host: async () => {}, whenReady: async () => {}, badDirectory: "", alias: "", link: "" };
  const app = Object.assign(new EventEmitter(), {
    isReady: () => state.ready,
    commandLine: { hasSwitch: (name: string) => state.switch === name },
    setPath: (name: string, value: string) => { events.push("path:" + name + ":" + value); },
    enableSandbox: () => { events.push("sandbox"); },
    disableHardwareAcceleration: () => { events.push("software"); },
    whenReady: async () => { events.push("ready"); await state.whenReady(); },
    exit: (code: number) => { exits.push(code); },
  });
  const directories: string[] = [];
  const ports: TeamRuntimeElectronEntryPorts = {
    process: p, app: app as unknown as TeamRuntimeElectronEntryPorts["app"],
    files: {
      lstat: directory => ({ isDirectory: () => directory !== state.badDirectory, isSymbolicLink: () => directory === state.link }),
      realpath: directory => directory === state.alias ? "C:\\Users\\someone" : directory,
      mkdir: directory => { events.push("mkdir:" + directory); if (directories.includes(directory)) throw Error("EEXIST"); directories.push(directory); },
    },
    openPipe: () => { events.push("pipe"); return { input, output }; },
    runHost: async (reader, writer) => {
      assert.equal(reader, input); assert.equal(writer, output); events.push("host"); await state.host();
    },
    reportFailure: error => { failures.push(error); },
  };
  return { ports, p, state, app, events, failures, exits, directories, input, output };
}
const tick = () => new Promise<void>(resolve => setImmediate(resolve));

test("importing the entry does not load Electron or the capture host", () => {
  assert.equal(process.versions.electron, undefined);
  assert.equal(Object.keys(require.cache).some(file => /[\\/]electron[\\/]index\.js$/.test(file)), false);
  assert.equal(Object.keys(require.cache).some(file => /team-runtime-electron-(host|target)\.(ts|js)$/.test(file)), false);
});

test("rejects an existing client or non-Electron process before mutations", async t => {
  for (const mode of ["linux", "renderer", "no-electron", "already-ready"] as const) await t.test(mode, async () => {
    const f = fixture();
    if (mode === "linux") f.p.platform = "linux";
    if (mode === "renderer") f.p.type = "renderer";
    if (mode === "no-electron") f.p.electronVersion = "";
    if (mode === "already-ready") f.state.ready = true;
    await assert.rejects(runTeamRuntimeElectronEntry(f.ports), /dedicated_process_required/);
    assert.deepEqual(f.events, []); assert.deepEqual(f.exits, []);
  });
});

test("accepts only the fixed native-owner argument shape", async t => {
  for (const mode of ["extra", "missing", "exe", "entry", "execArgv", "no-sandbox", "remote-debugging-port"] as const) await t.test(mode, async () => {
    const f = fixture();
    if (mode === "extra") f.p.argv.push("--no-sandbox");
    if (mode === "missing") f.p.argv.pop();
    if (mode === "exe") f.p.argv[0] = "C:\\other.exe";
    if (mode === "entry") f.p.argv[1] = "C:\\other.cjs";
    if (mode === "execArgv") f.p.execArgv.push("--inspect");
    if (mode === "no-sandbox" || mode === "remote-debugging-port") f.state.switch = mode;
    await assert.rejects(runTeamRuntimeElectronEntry(f.ports), /arguments/);
    assert.deepEqual(f.events, []); assert.deepEqual(f.exits, []);
  });
});

test("rejects scratch aliases and paths differing from the native-owned cwd", async t => {
  const invalid = ["operation",
    "\\\\server\\share\\operation", "D:/team-scratch/operation", "D:\\team-scratch\\x\\..\\operation",
    "D:\\team-scratch\\operation\\", "D:\\team-scratch\\operation:stream", "D:\\team-scratch\\name.",
    "D:\\team-scratch\\name ", "D:\\team-scratch\\NUL", "D:\\team-scratch\\COM1.txt", "D:\\team-scratch\\" + "a".repeat(240)];
  for (const [index, directory] of invalid.entries()) await t.test("lexical-" + index, async () => {
    const f = fixture(); f.p.argv[2] = f.p.workingDirectory = directory;
    await assert.rejects(runTeamRuntimeElectronEntry(f.ports), /scratch_path/); assert.deepEqual(f.events, []);
  });
  for (const directory of ["D:\\team-scratch", "D:\\team-scratcher\\operation", "D:\\team-scratch\\operation"]) await t.test("cwd-mismatch:" + directory, async () => {
    const f = fixture(); f.p.argv[2] = directory;
    await assert.rejects(runTeamRuntimeElectronEntry(f.ports), /scratch_path/); assert.deepEqual(f.events, []);
  });
  for (const [field, directory] of [["link", scratch], ["link", "D:\\team-scratch\\team-entry-test"],
    ["alias", "D:\\team-scratch"], ["badDirectory", scratch]] as const) await t.test(field + ":" + directory, async () => {
    const f = fixture(); f.state[field] = directory;
    await assert.rejects(runTeamRuntimeElectronEntry(f.ports), /scratch_identity/);
    assert.deepEqual(f.events, []); assert.deepEqual(f.exits, []);
  });
});

test("the trusted owner's directory is not restricted to a developer drive", async () => {
  const f = fixture();
  f.p.argv[2] = f.p.workingDirectory = "C:\\Users\\Developer\\AppData\\Local\\TeamCapture\\operation";
  await runTeamRuntimeElectronEntry(f.ports);
  assert.deepEqual(f.exits, [0]);
  assert.equal(f.directories.every(directory => directory.startsWith(f.p.workingDirectory + "\\")), true);
  f.input.destroy(); f.output.destroy();
});

test("waits for host close before exiting and keeps only the private pipe", async () => {
  const f = fixture(); let ready!: () => void, closed!: () => void, completed = false;
  f.state.whenReady = () => new Promise<void>(resolve => { ready = resolve; });
  f.state.host = () => new Promise<void>(resolve => { closed = resolve; });
  const running = runTeamRuntimeElectronEntry(f.ports).then(() => { completed = true; });
  await tick();
  assert.equal(f.events[0], "sandbox");
  assert.deepEqual(f.events.slice(1, 5), ["userData", "sessionData", "crashDumps", "logs"].map(name => "mkdir:" + path.join(scratch, name)));
  assert.deepEqual(f.events.slice(5, 9), ["userData", "sessionData", "crashDumps", "logs"].map(name => "path:" + name + ":" + path.join(scratch, name)));
  assert.deepEqual(f.events.slice(9), ["software", "ready"]);
  assert.equal(f.app.listenerCount("window-all-closed"), 1); assert.equal(completed, false);
  ready(); await tick();
  assert.deepEqual(f.events.slice(-2), ["pipe", "host"]);
  f.app.emit("window-all-closed"); await tick();
  assert.equal(completed, false); assert.deepEqual(f.exits, []);
  closed(); await running;
  assert.deepEqual(f.exits, [0]); assert.deepEqual(f.failures, []);
  assert.equal(f.app.listenerCount("window-all-closed"), 0); assert.equal(f.input.isPaused(), true);
  assert.equal(f.input.destroyed, false); assert.equal(f.output.destroyed, false);
  f.input.destroy(); f.output.destroy();
});

test("failure paths terminate the owned child with failure and retain state", async t => {
  for (const mode of ["existing-state", "set-path", "ready", "pipe", "host-close", "report", "pause"] as const) await t.test(mode, async () => {
    const f = fixture(), original = Error(mode);
    if (mode === "existing-state") f.directories.push(path.join(scratch, "sessionData"));
    if (mode === "set-path") f.app.setPath = () => { throw original; };
    if (mode === "ready") f.state.whenReady = async () => { throw original; };
    if (mode === "pipe") f.ports.openPipe = () => { throw original; };
    if (mode === "host-close" || mode === "report") f.state.host = async () => { throw original; };
    if (mode === "report") f.ports.reportFailure = () => { throw Error("diagnostic-unwritable"); };
    if (mode === "pause") f.input.pause = () => { throw original; };
    await runTeamRuntimeElectronEntry(f.ports);
    assert.deepEqual(f.exits, [1]); assert.ok(f.directories.length > 0);
    if (mode !== "report") assert.equal((f.failures[0] as Error).message, mode === "existing-state" ? "EEXIST" : mode);
    assert.equal(f.app.listenerCount("window-all-closed"), 0);
    if (["existing-state", "set-path", "ready", "pipe"].includes(mode)) assert.equal(f.events.includes("host"), false);
    if (mode === "existing-state") assert.equal(f.events.some(event => event.startsWith("path:")), false);
    f.input.destroy(); f.output.destroy();
  });
});

test("real filesystem creates isolated state once and refuses reuse without a browser", async () => {
  const parent = process.env.TEAM_ENTRY_TEST_SCRATCH;
  assert.ok(parent && path.isAbsolute(parent) && parent.toLowerCase().startsWith("D:\\team-scratch\\"));
  const directory = mkdtempSync(path.join(parent, "entry-state-"));
  const f = fixture(); f.p.argv[2] = f.p.workingDirectory = directory;
  const realPorts = { ...f.ports, files: { lstat: lstatSync, realpath: realpathSync.native, mkdir: (name: string) => mkdirSync(name) } };
  await runTeamRuntimeElectronEntry(realPorts);
  assert.deepEqual(f.exits, [0]);
  for (const name of ["userData", "sessionData", "crashDumps", "logs"]) assert.equal(lstatSync(path.join(directory, name)).isDirectory(), true);
  const second = fixture(); second.p.argv[2] = second.p.workingDirectory = directory;
  await runTeamRuntimeElectronEntry({ ...second.ports, files: realPorts.files });
  assert.deepEqual(second.exits, [1]); assert.equal((second.failures[0] as NodeJS.ErrnoException).code, "EEXIST");
  assert.deepEqual(second.events, ["sandbox"]);
  f.input.destroy(); f.output.destroy(); second.input.destroy(); second.output.destroy();
});

test("the dedicated host enables native sandbox before any startup or pipe", async () => {
  const f = fixture(); await runTeamRuntimeElectronEntry(f.ports);
  assert.equal(f.events[0], "sandbox");
  assert.ok(f.events.indexOf("sandbox") < f.events.indexOf("ready"));
  assert.ok(f.events.indexOf("sandbox") < f.events.indexOf("host"));
  f.input.destroy(); f.output.destroy();
});
