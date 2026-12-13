// Exercise the compiled --stdio command with a private temporary directory.
// node scripts/test-wasi.mjs /path/to/tasks.wasm
import assert from 'node:assert/strict';
import { closeSync, copyFileSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { WASI } from 'node:wasi';

const module = await WebAssembly.compile(readFileSync(process.argv[2]));
const dir = mkdtempSync(join(tmpdir(), 'tasks-wasi-'));
const file = name => join(dir, name);

function request(frame, allow = true) {
  writeFileSync(file('request'), JSON.stringify(frame) + '\n');
  const stdin = openSync(file('request'), 'r');
  const stdout = openSync(file('response'), 'w');
  try {
    const wasi = new WASI({
      version: 'preview1', args: ['tasks-api', '--stdio'], stdin, stdout,
      env: { HOME:'/library', TASKS_DIR:'/library', TASKS_TIMEZONE:'Etc/UTC' },
      preopens: { '/library':dir }, returnOnExit:true
    });
    const modes = [];
    let held = null;
    const tasks = {
      lock(fd, mode) {
        assert.equal(held, null);
        modes.push(mode);
        if (!allow) return 0;
        held = fd;
        return 1;
      },
      unlock(fd) {
        assert.equal(held, fd);
        held = null;
      }
    };
    const instance = new WebAssembly.Instance(module, {...wasi.getImportObject(), tasks});
    assert.equal(wasi.start(instance), 0);
    assert.equal(held, null);
    return {...JSON.parse(readFileSync(file('response'), 'utf8')), modes};
  } finally {
    closeSync(stdin);
    closeSync(stdout);
  }
}

try {
  copyFileSync(new URL('../testdata/fixtures/valid/single-task/store/tasks.jsonl', import.meta.url), file('tasks.jsonl'));
  const get = {method:'GET', path:'/api/v1/tasks/00000001'};
  const before = request(get);
  assert.equal(before.status, 200);
  assert.ok(before.modes.includes(1));
  const edit = {...get, method:'PATCH', if_match:before.etag, body:{title:'Water the fern'}};
  const bytes = readFileSync(file('tasks.jsonl'));
  const denied = request(edit, false);
  assert.equal(denied.status, 503);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), bytes);
  const updated = request(edit);
  assert.equal(updated.status, 200);
  assert.ok(updated.modes.includes(2));
  assert.equal(request(get).body.data.title, edit.body.title);
  assert.equal(request(edit).status, 412);
  console.log(JSON.stringify({ok:true, target:'wasip1', refusedLock:denied.status, stale:412}));
} finally {
  rmSync(dir, {recursive:true, force:true});
}
