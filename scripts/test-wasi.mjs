// Exercise the compiled --stdio command with a private temporary directory.
// node scripts/test-wasi.mjs /path/to/tasks.wasm [/path/to/reactor.wasm]
// With a reactor build (docs/api/stdio.md, "One instance for many frames")
// the same journey runs again through one instance kept across frames, then
// checks what only a long-lived instance can get wrong.
// Build the module as docs/api/stdio.md says, with -tags timetzdata: the import
// checks below fail when the zone database is missing.
import assert from 'node:assert/strict';
import { closeSync, copyFileSync, mkdtempSync, openSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { WASI } from 'node:wasi';

const module = await WebAssembly.compile(readFileSync(process.argv[2]));
const reactorModule = process.argv[3] ? await WebAssembly.compile(readFileSync(process.argv[3])) : null;
let dir;
const file = name => join(dir, name);

// store.StoreRevisionForContents for a pair with no archive.
function revisionOf(live) {
  const bytes = Buffer.from(live, 'utf8');
  const size = Buffer.alloc(8);
  size.writeBigUInt64BE(BigInt(bytes.length));
  return 's1.' + createHash('sha256').update(size).update(bytes).update(Buffer.alloc(8, 0xff)).digest('hex');
}

function command(frame, allow = true) {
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

// One instance for every frame of a pass. The environment travels with each
// call, so a zone can change between frames.
let reactor = null;
let timezone = 'Etc/UTC';
function reactorRequest(frame, allow = true, env = null) {
  if (!reactor) {
    const wasi = new WASI({version:'preview1', preopens:{'/library':dir}, returnOnExit:false});
    const state = {held:null, modes:[], allow:true};
    const tasks = {
      lock(fd, mode) {
        assert.equal(state.held, null);
        state.modes.push(mode);
        if (!state.allow) return 0;
        state.held = fd;
        return 1;
      },
      unlock(fd) {
        assert.equal(state.held, fd);
        state.held = null;
      }
    };
    const instance = new WebAssembly.Instance(reactorModule, {...wasi.getImportObject(), tasks});
    wasi.initialize(instance);
    reactor = {exports:instance.exports, state};
  }
  const {exports, state} = reactor;
  state.modes = [];
  state.allow = allow;
  const environment = new TextEncoder().encode((env ?? ['HOME=/library', 'TASKS_DIR=/library', 'TASKS_TIMEZONE=' + timezone]).join('\0'));
  const line = new TextEncoder().encode(JSON.stringify(frame) + '\n');
  const at = exports.tasks_buffer(environment.length + line.length);
  new Uint8Array(exports.memory.buffer, at, environment.length).set(environment);
  new Uint8Array(exports.memory.buffer, at + environment.length, line.length).set(line);
  const length = exports.tasks_request(environment.length, line.length);
  assert.equal(state.held, null);
  if (length < 0) return {refused:true, modes:state.modes};
  const text = new TextDecoder().decode(new Uint8Array(exports.memory.buffer, exports.tasks_buffer(0), length));
  assert.ok(text.endsWith('\n') && !text.slice(0, -1).includes('\n'));
  return {...JSON.parse(text), modes:state.modes};
}

let request = command;
function journey() {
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
  assert.deepEqual(updated.modes, [2]);
  const snapshot = request({method:'GET', path:'/api/v1/snapshot?closed=today&include=history,capabilities'});
  assert.equal(snapshot.status, 200);
  assert.deepEqual(snapshot.modes, [1]);
  assert.equal(snapshot.body.meta.store_revision, updated.body.meta.store_revision);
  assert.deepEqual(snapshot.body.data.tasks[0], updated.body.data);
  assert.deepEqual(snapshot.body.data.history, request({method:'GET', path:'/api/v1/history'}).body.data);
  assert.deepEqual(snapshot.body.data.capabilities, request({method:'GET', path:'/api/v1/meta'}).body.data.capabilities);
  assert.equal(request(get).body.data.title, edit.body.title);
  assert.equal(request(edit).status, 412);

  // Import a file the way a browser host does: it reads the bytes and sends
  // the text. The file is read before any lock; a preview then takes only
  // the shared lock and leaves the library alone, and the apply is one
  // exclusive write that one undo takes back.
  const source = readFileSync(new URL('../testdata/fixtures/import/todoist-project.csv', import.meta.url), 'utf8');
  const library = readFileSync(file('tasks.jsonl'));
  const preview = request({method:'POST', path:'/api/v1/imports/preview', body:{source}});
  assert.equal(preview.status, 200);
  assert.ok(!preview.modes.includes(2));
  assert.equal(preview.body.data.format, 'todoist');
  assert.equal(preview.body.data.counts.items, 11);
  // Zones resolve as they do natively: a timed date keeps its IANA zone, and
  // no item says its zone is unknown.
  const seeds = preview.body.data.items.find(item => item.title === 'Order seeds');
  assert.deepEqual(seeds.scheduled, {date:'2027-03-15', time:'09:30', timezone:'Europe/London'});
  assert.ok(preview.body.data.items.every(item => item.warnings.every(warning => warning.code !== 'unknown_timezone')));
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);
  // A preview with a selection says where a chosen subtask lands before
  // anything is written: its parent comes along as an open container. The
  // token is the same for any selection.
  const chosen = request({method:'POST', path:'/api/v1/imports/preview', body:{source, select:{refs:['2']}}});
  assert.equal(chosen.status, 200);
  assert.equal(chosen.body.data.token, preview.body.data.token);
  assert.deepEqual(chosen.body.data.items[0].outcome.action, 'carry');
  assert.equal(chosen.body.data.items[1].outcome.under.ref, '1');
  assert.equal(chosen.body.data.counts.will_carry, 1);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);
  const apply = {method:'POST', path:'/api/v1/imports', body:{source, token:preview.body.data.token}};
  assert.equal(request(apply, false).status, 503);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);
  const imported = request(apply);
  assert.equal(imported.status, 200);
  assert.ok(imported.modes.includes(2));
  assert.equal(imported.body.data.counts.created, preview.body.data.counts.will_create);
  assert.equal(request(apply).status, 412);
  const again = request({method:'POST', path:'/api/v1/imports/preview', body:{source}});
  assert.equal(again.body.data.counts.will_create, 0);
  const undone = request({method:'POST', path:'/api/v1/history/undo', body:{store_revision:imported.body.meta.store_revision}});
  assert.equal(undone.status, 200);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);
  // Undo put the library back at the revision the token was made for, so
  // the same token applies again, and one more undo takes it back again.
  const reapplied = request(apply);
  assert.equal(reapplied.status, 200);
  assert.equal(reapplied.body.data.counts.created, imported.body.data.counts.created);
  assert.equal(request({method:'POST', path:'/api/v1/history/undo', body:{store_revision:reapplied.body.meta.store_revision}}).status, 200);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);

  // A part, then the whole. The parent that came along as a container is
  // filled in by the second import, which says so, and each undo takes back
  // exactly one of the two.
  const part = request({method:'POST', path:'/api/v1/imports', body:{source, token:chosen.body.data.token, select:{refs:['2']}}});
  assert.equal(part.status, 200);
  assert.equal(part.body.data.counts.carried, 1);
  const partly = readFileSync(file('tasks.jsonl'));
  const rest = request({method:'POST', path:'/api/v1/imports/preview', body:{source}});
  assert.equal(rest.body.data.items[0].outcome.action, 'fill');
  assert.deepEqual(rest.body.data.items[0].fills.sets, ['state', 'priority', 'tags', 'deadline', 'notes']);
  assert.equal(rest.body.data.items[0].duplicate, null);
  assert.equal(rest.body.data.counts.will_fill, 1);
  const filled = request({method:'POST', path:'/api/v1/imports', body:{source, token:rest.body.data.token}});
  assert.equal(filled.status, 200);
  assert.equal(filled.body.data.counts.filled, 1);
  assert.equal(filled.body.data.filled[0].id, part.body.data.created[0].id);
  assert.equal(request({method:'POST', path:'/api/v1/history/undo', body:{store_revision:filled.body.meta.store_revision}}).status, 200);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), partly);
  assert.equal(request({method:'POST', path:'/api/v1/history/undo', body:{store_revision:part.body.meta.store_revision}}).status, 200);
  assert.deepEqual(readFileSync(file('tasks.jsonl')), library);

  // Rejoin after Disconnect: the library renamed the task while this device
  // was away. Review takes only the shared lock; join and Undo are exclusive.
  const exported = request({sync:'export'}).body.data;
  const live = exported.live.replace('"title":"Water the fern"', '"title":"Water the fern weekly"');
  const remote = {live, archive:null, revision:revisionOf(live)};
  const reviewed = request({sync:'review', body:{remote}});
  assert.equal(reviewed.status, 200);
  assert.ok(!reviewed.modes.includes(2));
  assert.equal(reviewed.body.data.differs.length, 1);
  assert.equal(reviewed.body.data.differs[0].fields[0], 'title');
  const rejoin = {sync:'join', if_match:exported.revision, body:{remote, prefer:'library', token:reviewed.body.data.token}};
  assert.equal(request({...rejoin, body:{remote, token:reviewed.body.data.token}}).body.error.code, 'sync_conflict');
  const joined = request(rejoin);
  assert.equal(joined.status, 200);
  assert.ok(joined.modes.includes(2));
  assert.equal(joined.body.data.revision, remote.revision);
  const recovery = request({sync:'recovery'}).body.data;
  assert.equal(recovery.undo_available, true);
  const restored = request({sync:'restore', if_match:remote.revision, body:{rejoin:joined.body.meta.rejoin}});
  assert.equal(restored.status, 200);
  assert.equal(readFileSync(file('tasks.jsonl'), 'utf8'), exported.live);

  return {rejoined:joined.body.meta.changed, refusedLock:denied.status, stale:412, imported:imported.body.data.counts.created, filled:filled.body.data.counts.filled};
}

// What only an instance kept across frames can get wrong: bytes another
// writer changed between frames (same length, so only content can tell),
// a zone that changed, and a configuration --stdio would refuse.
function longLived() {
  const get = {method:'GET', path:'/api/v1/tasks/00000001'};
  const before = request(get);
  assert.equal(before.status, 200);
  const bytes = readFileSync(file('tasks.jsonl'), 'utf8');
  const title = before.body.data.title;
  const renamed = title.replace(/^./, c => c === 'X' ? 'Y' : 'X');
  writeFileSync(file('tasks.jsonl'), bytes.replace(JSON.stringify(title), JSON.stringify(renamed)));
  const after = request(get);
  assert.equal(after.body.data.title, renamed);
  assert.notEqual(after.etag, before.etag);
  assert.equal(request({...get, method:'PATCH', if_match:before.etag, body:{title:'Stale'}}).status, 412);
  writeFileSync(file('tasks.jsonl'), bytes);
  assert.equal(request(get).etag, before.etag);

  assert.equal(request({method:'GET', path:'/api/v1/meta'}).body.data.timezone, 'Etc/UTC');
  timezone = 'Asia/Tokyo';
  assert.equal(request({method:'GET', path:'/api/v1/meta'}).body.data.timezone, 'Asia/Tokyo');
  timezone = 'Etc/UTC';

  assert.ok(request(get, true, ['HOME=/library', 'TASKS_TIMEZONE=Etc/UTC', 'TASKS_FILE=/library/tasks.jsonl']).refused);
  assert.ok(request(get, true, ['HOME=/library', 'TASKS_DIR=/library', 'TASKS_TIMEZONE=Nowhere/Else']).refused);
  // Configuration is checked before the frame's size, as --stdio starts
  // before it reads a line.
  assert.ok(request({method:'POST', path:'/api/v1/tasks', body:{title:'x'.repeat(33 << 20)}}, true, ['HOME=/library', 'TASKS_TIMEZONE=Etc/UTC', 'TASKS_FILE=/library/tasks.jsonl']).refused);
  assert.equal(request({method:'POST', path:'/api/v1/tasks', body:{title:'x'.repeat(33 << 20)}}).status, 413);
  assert.equal(request(get).status, 200);
}

function pass(run) {
  dir = mkdtempSync(join(tmpdir(), 'tasks-wasi-'));
  try { return run(); }
  finally { rmSync(dir, {recursive:true, force:true}); }
}

const result = pass(journey);
const summary = {ok:true, target:'wasip1', ...result};
if (reactorModule) {
  request = reactorRequest;
  assert.deepEqual(pass(() => { reactor = null; return journey(); }), result);
  pass(() => { reactor = null; copyFileSync(new URL('../testdata/fixtures/valid/single-task/store/tasks.jsonl', import.meta.url), file('tasks.jsonl')); longLived(); });
  summary.reactor = true;
}
console.log(JSON.stringify(summary));
