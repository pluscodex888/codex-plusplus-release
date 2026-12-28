'use strict';
// Embedded fixed runner, never a model-supplied command. Its return values are
// untrusted observations: only the native parent owns expected values/verdicts.
const fs = require('node:fs');
const read = fs.readSync.bind(fs), write = fs.writeSync.bind(fs);
const parse = JSON.parse.bind(JSON), stringify = JSON.stringify.bind(JSON);
const exit = process.exit.bind(process), bytes = Buffer.from.bind(Buffer);
const source = process.argv[2];
const chunks = []; let total = 0;
for (;;) {
  const b = Buffer.alloc(4096), n = read(0, b, 0, b.length, null);
  if (!n) exit(40);
  total += n; if (total > 32768) exit(41);
  const end = b.subarray(0, n).indexOf(0);
  chunks.push(b.subarray(0, end < 0 ? n : end));
  if (end >= 0) { if (end !== n - 1) exit(42); break; }
}
const request = parse(Buffer.concat(chunks).toString('utf8'));
const emit = value => { const b = bytes(stringify(value) + '\0', 'utf8'); if (b.length > 32768) exit(43); let off=0; while(off<b.length){const n=write(1,b,off,b.length-off);if(n<=0)exit(44);off+=n;} };
const finite = (v, depth=0, seen=new Set()) => {
  if(depth>64)throw Error('depth');
  if(v===null||typeof v==='boolean'||typeof v==='string')return;
  if(typeof v==='number'&&Number.isFinite(v))return;
  if(typeof v!=='object'||seen.has(v))throw Error('json');
  seen.add(v);for(const key of Object.keys(v))finite(v[key],depth+1,seen);seen.delete(v);
};
(async()=>{
  try {
    const project = require(source);
    if(typeof project.run!=='function')throw Error('entry');
    const value = await project.run(request.input);
    finite(value);
    emit({case_id:request.case_id,nonce:request.nonce,kind:'value',value});
    exit(0);
  } catch (_) {
    emit({case_id:request.case_id,nonce:request.nonce,kind:'exception'});
    exit(1);
  }
})().catch(()=>exit(45));
