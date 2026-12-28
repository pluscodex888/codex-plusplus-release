import { teamBytesDigest } from "./team-context-protocol";

const LIMIT = 1024 * 1024, CHUNK = 256 * 1024;
// Each read-only child measures the entire bounded file, then returns one
// base64 slice. Full-file digests bind all slices to the same observed bytes.
// Windows command/exec fixes outputBytesCap at 1 MiB; never raise that cap.
const READER = "const fs=require('node:fs'),crypto=require('node:crypto');const v=JSON.parse(Buffer.from(process.argv[1],'base64').toString('utf8'));"
  + "const fd=fs.openSync(v.path,'r');try{const bytes=Buffer.alloc(1048577);let count=0,n;while(count<bytes.length&&(n=fs.readSync(fd,bytes,count,bytes.length-count,count))>0)count+=n;"
  + "if(count>1048576)throw Error('team_file_too_large');const data=bytes.subarray(0,count);new TextDecoder('utf8',{fatal:true}).decode(data);"
  + "process.stdout.write(JSON.stringify({size:count,offset:v.offset,digest:crypto.createHash('sha256').update(data).digest('hex'),chunk:data.subarray(v.offset,v.offset+262144).toString('base64')}));}finally{fs.closeSync(fd)}";

export async function readTeamProjectFile(p: { path: string; nodeExecutable: string; signal: AbortSignal;
  assertActive(): void; execute(argv: string[], timeoutMs: number): Promise<Record<string, unknown>> }): Promise<Record<string, unknown>> {
  const parts: Buffer[] = []; let size: number | undefined, digest: string | undefined;
  const deadline = Date.now() + 30_000;
  for (let offset = 0; offset < LIMIT; offset += CHUNK) {
    p.signal.throwIfAborted(); p.assertActive();
    const remaining = deadline - Date.now(); if (remaining <= 0) throw Error("team_file_read_timeout");
    const payload = Buffer.from(JSON.stringify({ path: p.path, offset }), "utf8").toString("base64");
    const response = await p.execute([p.nodeExecutable, "-e", READER, payload], remaining);
    p.signal.throwIfAborted(); p.assertActive();
    if (response.exitCode !== 0) return response;
    let fact: any; try { fact = JSON.parse(String(response.stdout)); } catch { throw Error("team_file_read_invalid"); }
    if (!fact || !Number.isSafeInteger(fact.size) || fact.size < 0 || fact.size > LIMIT || fact.offset !== offset
      || typeof fact.digest !== "string" || !/^[a-f0-9]{64}$/.test(fact.digest) || typeof fact.chunk !== "string"
      || fact.chunk.length > Math.ceil(CHUNK / 3) * 4) throw Error("team_file_read_invalid");
    if (size !== undefined && (size !== fact.size || digest !== fact.digest)) throw Error("team_file_changed_during_read");
    size = fact.size; digest = fact.digest;
    const part = Buffer.from(fact.chunk, "base64");
    if (part.toString("base64") !== fact.chunk || part.length !== Math.min(CHUNK, size! - offset)) throw Error("team_file_read_invalid");
    parts.push(part);
    if (offset + part.length === size) {
      const bytes = Buffer.concat(parts); if (teamBytesDigest(bytes) !== digest) throw Error("team_file_read_invalid");
      return { ...response, stdout: JSON.stringify({ text: new TextDecoder("utf8", { fatal: true, ignoreBOM: true }).decode(bytes), digest }) };
    }
  }
  throw Error("team_file_read_invalid");
}
