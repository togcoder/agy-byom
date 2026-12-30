'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { ensureOnPath, onPath, BEGIN } = require('../lib/path');

// The Linux/macOS branch splits PATH on ':' and builds POSIX paths, so its tests
// only make sense on a POSIX host. The Windows branch has its own test below.
const posixOnly = { skip: process.platform === 'win32' && 'POSIX-only code path' };

function tmpHome() {
  return fs.mkdtempSync(path.join(os.tmpdir(), 'agy-path-'));
}

test('onPath matches the directory exactly, ignoring a trailing slash and Windows case', () => {
  assert.equal(onPath('/usr/bin:/home/a/.local/bin/', '/home/a/.local/bin', 'linux'), true);
  assert.equal(onPath('/usr/bin:/home/a/.local/binx', '/home/a/.local/bin', 'linux'), false);
  assert.equal(onPath('C:\\Windows;C:\\Users\\A\\agy-byom\\bin', 'c:\\users\\a\\AGY-BYOM\\bin', 'win32'), true);
  assert.equal(onPath('', '/x', 'linux'), false);
});

test('already on PATH: nothing is written', posixOnly, () => {
  const home = tmpHome();
  const bin = path.join(home, '.local', 'bin');
  const r = ensureOnPath({ platform: 'linux', vars: { PATH: `/usr/bin:${bin}`, SHELL: '/bin/bash' }, binDir: bin, home });
  assert.equal(r.status, 'already');
  assert.equal(fs.existsSync(path.join(home, '.bashrc')), false);
});

test('bash: adds one marked block to .bashrc and the login file, and is idempotent', posixOnly, () => {
  const home = tmpHome();
  fs.writeFileSync(path.join(home, '.bash_profile'), 'echo hi'); // no trailing newline
  const bin = path.join(home, '.local', 'bin');
  const vars = { PATH: '/usr/bin', SHELL: '/bin/bash' };
  const r1 = ensureOnPath({ platform: 'linux', vars, binDir: bin, home });
  assert.equal(r1.status, 'added');
  const rc = fs.readFileSync(path.join(home, '.bashrc'), 'utf8');
  assert.match(rc, /export PATH="\$HOME\/\.local\/bin:\$PATH"/);
  const login = fs.readFileSync(path.join(home, '.bash_profile'), 'utf8');
  assert.ok(login.startsWith('echo hi\n'), 'existing content is kept and separated');
  assert.equal(login.split(BEGIN).length - 1, 1);
  assert.equal(fs.existsSync(path.join(home, '.profile')), false, 'only the first login file is used');

  const r2 = ensureOnPath({ platform: 'linux', vars, binDir: bin, home });
  assert.equal(r2.status, 'already');
  assert.equal(fs.readFileSync(path.join(home, '.bashrc'), 'utf8'), rc, 'second run changes nothing');
});

test('zsh, fish and unknown shells use their own file', posixOnly, () => {
  const run = (shell) => {
    const home = tmpHome();
    const r = ensureOnPath({ platform: 'darwin', vars: { PATH: '/usr/bin', SHELL: shell }, binDir: path.join(home, '.local', 'bin'), home });
    return { home, r };
  };
  let { home, r } = run('/bin/zsh');
  assert.equal(r.status, 'added');
  assert.ok(fs.readFileSync(path.join(home, '.zshrc'), 'utf8').includes(BEGIN));
  ({ home, r } = run('/usr/bin/fish'));
  const fish = fs.readFileSync(path.join(home, '.config', 'fish', 'conf.d', 'agy-byom-path.fish'), 'utf8');
  assert.match(fish, /fish_add_path "\$HOME\/\.local\/bin"/);
  ({ home, r } = run(undefined));
  assert.ok(fs.readFileSync(path.join(home, '.profile'), 'utf8').includes(BEGIN));
});

test('opt-out and failures are reported, not thrown', () => {
  const home = tmpHome();
  const bin = path.join(home, 'bin');
  assert.equal(ensureOnPath({ platform: 'linux', vars: { PATH: '', AGY_BYOM_NO_MODIFY_PATH: '1' }, binDir: bin, home }).status, 'skipped');
  const fsx = { ...fs, appendFileSync() { throw new Error('read-only file system'); } };
  const r = ensureOnPath({ platform: 'linux', vars: { PATH: '', SHELL: '/bin/bash' }, binDir: bin, home, fsx });
  assert.equal(r.status, 'failed');
  assert.match(r.detail, /read-only/);
});

test('windows: updates user PATH via reg.exe and never invokes PowerShell', () => {
  const dir = 'C:\\Users\\A\\AppData\\Local\\agy-byom\\bin';

  const runReg = (queryResult, addResult = { status: 0, stdout: '' }) => {
    const calls = [];
    const spawn = (cmd, args) => {
      calls.push({ cmd, args });
      if (args[0] === 'query') return queryResult;
      if (args[0] === 'add') return addResult;
      throw new Error(`unexpected command: ${cmd}`);
    };
    const res = ensureOnPath({ platform: 'win32', vars: { PATH: 'C:\\Windows' }, binDir: dir, spawn });
    for (const c of calls) {
      assert.doesNotMatch(c.cmd, /powershell|pwsh/i, 'win32 must never invoke PowerShell');
      assert.equal(c.cmd, 'reg.exe');
    }
    return { res, calls };
  };

  // Preserves REG_EXPAND_SZ and strips trailing semicolons before appending.
  {
    const { res, calls } = runReg({
      status: 0,
      stdout: '\r\nHKEY_CURRENT_USER\\Environment\r\n    Path    REG_EXPAND_SZ    %USERPROFILE%\\bin;;\r\n',
    });
    assert.equal(res.status, 'added');
    assert.equal(calls.length, 2);
    assert.deepEqual(calls[1].args, [
      'add', 'HKCU\\Environment', '/v', 'Path', '/t', 'REG_EXPAND_SZ',
      '/d', `%USERPROFILE%\\bin;${dir}`, '/f',
    ]);
  }

  // Preserves REG_SZ and handles empty existing Path (no leading semicolon).
  {
    const { res, calls } = runReg({
      status: 0,
      stdout: 'HKEY_CURRENT_USER\\Environment\r\n    Path    REG_SZ    \r\n',
    });
    assert.equal(res.status, 'added');
    assert.deepEqual(calls[1].args, [
      'add', 'HKCU\\Environment', '/v', 'Path', '/t', 'REG_SZ', '/d', dir, '/f',
    ]);
  }

  // Missing Path value defaults to REG_EXPAND_SZ with just binDir.
  {
    const { res, calls } = runReg({
      status: 1,
      stderr: 'ERROR: The system was unable to find the specified registry key or value.',
    });
    assert.equal(res.status, 'added');
    assert.deepEqual(calls[1].args, [
      'add', 'HKCU\\Environment', '/v', 'Path', '/t', 'REG_EXPAND_SZ', '/d', dir, '/f',
    ]);
  }

  // Already present in registry Path: does not call reg.exe add.
  {
    const { res, calls } = runReg({
      status: 0,
      stdout: `HKEY_CURRENT_USER\\Environment\r\n    Path    REG_EXPAND_SZ    C:\\Tools;${dir.toUpperCase()}\\\r\n`,
    });
    assert.equal(res.status, 'already');
    assert.equal(calls.length, 1);
  }

  // Query error (e.g., denied) fails cleanly without calling add.
  {
    const { res, calls } = runReg({ status: 1, stderr: 'ERROR: Access is denied.' });
    assert.equal(res.status, 'failed');
    assert.match(res.detail, /denied/i);
    assert.equal(calls.length, 1);
  }

  // Add error fails cleanly.
  {
    const { res } = runReg(
      { status: 0, stdout: 'HKEY_CURRENT_USER\\Environment\r\n    Path    REG_SZ    C:\\Tools\r\n' },
      { status: 1, stderr: 'denied' },
    );
    assert.equal(res.status, 'failed');
    assert.match(res.detail, /denied/i);
  }
});
