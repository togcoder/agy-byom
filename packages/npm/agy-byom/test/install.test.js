'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { assetName, defaultBinDir } = require('../lib/platform');
const { parseSums } = require('../lib/checksum');
const { installBinary, runSetup, releaseBase, swapIn, removeOldBinaries } = require('../lib/install');

const sha = (buf) => crypto.createHash('sha256').update(buf).digest('hex');
const quiet = () => {};

// Serves a fake release: files maps URL path -> body (missing path -> 404).
async function fakeRelease(files) {
  const server = http.createServer((req, res) => {
    const body = files[req.url];
    if (body === undefined) {
      res.writeHead(404).end('nope');
      return;
    }
    res.writeHead(200).end(body);
  });
  await new Promise((r) => server.listen(0, '127.0.0.1', r));
  const base = `http://127.0.0.1:${server.address().port}`;
  return { base, close: () => new Promise((r) => server.close(r)) };
}

function tmpDir(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agy-byom-npm-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test('assetName matches the release asset names', () => {
  assert.equal(assetName('linux', 'x64'), 'agy-byom-linux-amd64');
  assert.equal(assetName('linux', 'arm64'), 'agy-byom-linux-arm64');
  assert.equal(assetName('android', 'arm64'), 'agy-byom-android-arm64');
  assert.equal(assetName('darwin', 'arm64'), 'agy-byom-darwin-arm64');
  assert.equal(assetName('win32', 'x64'), 'agy-byom-windows-amd64.exe');
});

test('assetName rejects platforms with no published build', () => {
  assert.throws(() => assetName('win32', 'arm64'), /No Windows arm64 build/);
  assert.throws(() => assetName('android', 'x64'), /Only an arm64 build/);
  assert.throws(() => assetName('freebsd', 'x64'), /Unsupported/);
  assert.throws(() => assetName('linux', 'ia32'), /Unsupported/);
});

test('defaultBinDir follows get.sh and get.cmd', () => {
  assert.equal(defaultBinDir('linux', {}, '/home/u'), path.join('/home/u', '.local', 'bin'));
  assert.equal(defaultBinDir('win32', { LOCALAPPDATA: 'C:\\L' }, 'C:\\U'), path.join('C:\\L', 'agy-byom', 'bin'));
  assert.equal(defaultBinDir('linux', { AGY_BYOM_BIN_DIR: '/opt/bin' }, '/home/u'), '/opt/bin');
});

test('parseSums handles BOM, CRLF and a binary-mode star', () => {
  const h = 'a'.repeat(64);
  const text = `\uFEFF${'b'.repeat(64)}  other\r\n${h.toUpperCase()} *agy-byom-linux-amd64\r\n`;
  assert.equal(parseSums(text, 'agy-byom-linux-amd64'), h);
  assert.equal(parseSums(text, 'agy-byom-missing'), null);
  assert.equal(parseSums('garbage', 'x'), null);
});

test('releaseBase pins the package version and honours overrides', () => {
  assert.deepEqual(releaseBase('1.5.6', {}), { base: 'https://github.com/minhdevtry/agy-byom/releases/download/v1.5.6', tag: 'v1.5.6' });
  assert.equal(releaseBase('0.0.0-dev', {}).tag, 'latest');
  assert.equal(releaseBase('1.5.6', { AGY_BYOM_VERSION: 'v1.5.5' }).tag, 'v1.5.5');
});

async function installWith(t, files, extraEnv = {}, platform = 'linux') {
  const rel = await fakeRelease(files);
  t.after(rel.close);
  const binDir = tmpDir(t);
  const run = () => installBinary({
    platform, arch: 'x64', binDir, version: '1.5.6', log: quiet, kill: () => {},
    env: { AGY_BYOM_RELEASE_BASE_URL: rel.base, ...extraEnv },
  });
  return { run, binDir };
}

test('installs a verified binary and leaves no download behind', async (t) => {
  const body = Buffer.from('#!/bin/sh\necho fake agy-byom\n');
  const { run, binDir } = await installWith(t, {
    '/agy-byom-linux-amd64': body,
    '/SHA256SUMS.txt': `${sha(body)}  agy-byom-linux-amd64\n`,
  });
  const dest = await run();
  assert.equal(dest, path.join(binDir, 'agy-byom'));
  assert.deepEqual(fs.readFileSync(dest), body);
  if (process.platform !== 'win32') assert.ok(fs.statSync(dest).mode & 0o111, 'binary must be executable');
  assert.deepEqual(fs.readdirSync(binDir), ['agy-byom']);
});

test('replaces an existing binary', async (t) => {
  const body = Buffer.from('new');
  const { run, binDir } = await installWith(t, {
    '/agy-byom-linux-amd64': body,
    '/SHA256SUMS.txt': `${sha(body)}  agy-byom-linux-amd64\n`,
  });
  fs.writeFileSync(path.join(binDir, 'agy-byom'), 'old');
  await run();
  assert.equal(fs.readFileSync(path.join(binDir, 'agy-byom'), 'utf8'), 'new');
});

test('a checksum mismatch aborts and installs nothing', async (t) => {
  const { run, binDir } = await installWith(t, {
    '/agy-byom-linux-amd64': Buffer.from('tampered'),
    '/SHA256SUMS.txt': `${sha(Buffer.from('original'))}  agy-byom-linux-amd64\n`,
  });
  fs.writeFileSync(path.join(binDir, 'agy-byom'), 'old');
  await assert.rejects(run, /Checksum mismatch/);
  assert.equal(fs.readFileSync(path.join(binDir, 'agy-byom'), 'utf8'), 'old', 'the existing binary must survive');
  assert.deepEqual(fs.readdirSync(binDir), ['agy-byom']);
});

test('fails closed when SHA256SUMS.txt is missing or lacks the asset', async (t) => {
  const body = Buffer.from('x');
  const noSums = await installWith(t, { '/agy-byom-linux-amd64': body });
  await assert.rejects(noSums.run, /refusing to install an unverified binary/);
  const noEntry = await installWith(t, {
    '/agy-byom-linux-amd64': body,
    '/SHA256SUMS.txt': `${sha(body)}  agy-byom-darwin-arm64\n`,
  });
  await assert.rejects(noEntry.run, /No checksum entry/);
  assert.deepEqual(fs.readdirSync(noEntry.binDir), []);
});

test('AGY_BYOM_SKIP_CHECKSUM=1 installs without a sums file', async (t) => {
  const { run, binDir } = await installWith(t, { '/agy-byom-linux-amd64': Buffer.from('x') }, { AGY_BYOM_SKIP_CHECKSUM: '1' });
  await run();
  assert.ok(fs.existsSync(path.join(binDir, 'agy-byom')));
});

test('a missing release asset is a clear error', async (t) => {
  const { run } = await installWith(t, {});
  await assert.rejects(run, /HTTP 404/);
});

test('swapIn on Windows keeps the old file as .old and stops nothing when rename works', (t) => {
  const dir = tmpDir(t);
  const dest = path.join(dir, 'agy-byom.exe');
  const tmp = `${dest}.download`;
  fs.writeFileSync(dest, 'old');
  fs.writeFileSync(tmp, 'new');
  let killed = false;
  swapIn(tmp, dest, 'win32', () => { killed = true; });
  assert.equal(fs.readFileSync(dest, 'utf8'), 'new');
  assert.equal(fs.readFileSync(`${dest}.old`, 'utf8'), 'old');
  assert.equal(killed, false);
});

test('runSetup runs install, install-plugin, fix, doctor, restart and stops on a fatal failure', () => {
  const seen = [];
  assert.equal(runSetup('bin', (b, args) => { seen.push(args[0]); return 0; }, quiet), 0);
  assert.deepEqual(seen, ['install', 'install-plugin', 'fix', 'doctor', 'restart-antigravity']);

  const noRestart = [];
  runSetup('bin', (b, args) => { noRestart.push(args[0]); return 0; }, quiet, { restart: false });
  assert.deepEqual(noRestart, ['install', 'install-plugin', 'fix', 'doctor'], '--no-restart skips the reload');

  const seen2 = [];
  assert.equal(runSetup('bin', (b, args) => { seen2.push(args[0]); return args[0] === 'install' ? 3 : 0; }, quiet), 3);
  assert.deepEqual(seen2, ['install']);

  const seen3 = [];
  assert.equal(runSetup('bin', (b, args) => { seen3.push(args[0]); return ['doctor', 'fix', 'restart-antigravity'].includes(args[0]) ? 1 : 0; }, quiet), 0, 'a failing fix, doctor or restart must not fail the install');
  assert.deepEqual(seen3, ['install', 'install-plugin', 'fix', 'doctor', 'restart-antigravity'], 'later steps still run after a failing one');
});

test('removeOldBinaries skips a locked .old instead of aborting the install', () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'agy-byom-old-'));
  for (const f of ['agy-byom.exe', 'agy-byom.exe.old', 'agy-byom.exe.old.1-2', 'other.txt']) {
    fs.writeFileSync(path.join(dir, f), 'x');
  }
  const locked = path.join(dir, 'agy-byom.exe.old');
  const rm = (p, o) => {
    if (p === locked) throw Object.assign(new Error('EPERM: operation not permitted, unlink'), { code: 'EPERM' });
    fs.rmSync(p, o);
  };
  assert.doesNotThrow(() => removeOldBinaries(dir, rm));
  assert.deepEqual(fs.readdirSync(dir).sort(), ['agy-byom.exe', 'agy-byom.exe.old', 'other.txt']);
  fs.rmSync(dir, { recursive: true, force: true });
});
