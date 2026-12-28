import { strict as assert } from "node:assert";
import { test } from "node:test";
import { denyTeamRuntimeDeviceAccess } from "./team-runtime-electron-boundary";
import { TeamRuntimeElectronTarget } from "./team-runtime-electron-target";

test("private session denies device and screen grants without selecting a source", () => {
  let device: (...args: any[]) => boolean = () => true;
  let screen: (...args: any[]) => void = () => { throw Error("missing handler"); };
  denyTeamRuntimeDeviceAccess({ setDevicePermissionHandler: handler => { device = handler!; },
    setDisplayMediaRequestHandler: handler => { screen = handler!; } });
  for (const deviceType of ["usb", "hid", "serial"]) assert.equal(device({ deviceType, origin: "https://team-capture.invalid" }), false);
  let selected: unknown;
  screen({ securityOrigin: "https://team-capture.invalid", audioRequested: true, videoRequested: true }, (value: unknown) => { selected = value; });
  assert.deepEqual(selected, {});
});

test("native renderer identity reads WebContents PID; absent PID is not invented", () => {
  const owner: any = Object.create(TeamRuntimeElectronTarget.prototype);
  let pid = 415;
  Object.assign(owner, { input: { signal: new AbortController().signal, deadline: Date.now() + 1000 }, targetID: "owned-target",
    contents: { id: 7, isDestroyed: () => false, getOSProcessId: () => pid } });
  assert.deepEqual(owner.nativeProcessIdentity(), { pid: 415, webContentsId: 7, targetId: "owned-target" });
  for (const invalid of [0, -1, 0.5, NaN]) { pid = invalid; assert.throws(() => owner.nativeProcessIdentity(), /renderer_process_missing/); }
});
