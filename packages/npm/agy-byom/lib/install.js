'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { assetName, binaryName } = require('./platform');
const { parseSums, sha256File } = require('./checksum');

const REPO = 'minhdevtry/agy-byom';

function releaseBase(version, env) {
  const tag = env.AGY_BYOM_VERSION || (version && version !== '0.0.0-dev' ? `v${version}` : '');
  const base = env.AGY_BYOM_RELEASE_BASE_URL; // test hook: serve releases from a local server
  if (base) return { base: base.replace(/\/$/, ''), tag: tag || 'latest' };
  return tag
    ? { base: `https://github.com/${REPO}/releases/download/${tag}`, tag }
    : { base: `https://github.com/${REPO}/releases/latest/download`, tag: 'latest' };
}

async function download(fetchFn, url, dest) {
  const res = await fetchFn(url, { redirect: 'follow' });
  if (!res.ok) throw new Error(`GET ${url} failed: HTTP ${res.status}`);
  fs.writeFileSync(dest, Buffer.from(await res.arrayBuffer()), { mode: 0o755 });
}

// Moves tmp onto dest. A running agy-byom.exe cannot be overwritten on
// Windows, so the old file is renamed aside first (and the fallback kill hook
// is invoked only if renaming fails), like get.cmd does. This avoids touching
// running `agy-byom mcp` processes during normal updates.
function swapIn(tmp, dest, platform, kill) {
  if (!fs.existsSync(dest) || platform !== 'win32') {
    fs.renameSync(tmp, dest); // POSIX: atomic replace, safe while the old binary runs
    return;
  }
  let backup = `${dest}.old`;
  const attempts = 5;
  for (let i = 1; i <= attempts; i++) {
    try {
      try { fs.rmSync(backup, { force: true }); } catch { backup = `${dest}.old.${process.pid}-${Date.now()}`; }
      fs.renameSync(dest, backup);
      try {
        fs.renameSync(tmp, dest);
      } catch (err) {
        fs.renameSync(backup, dest);
        throw err;
      }
      return;
    } catch (err) {
      if (i === attempts) throw new Error(`Could not replace ${dest} (is agy-byom still running?): ${err.message}`);
      if (i === 2) kill();
    }
  }
}

// Deletes agy-byom.exe.old* left by earlier swaps. A copy that is still
// running (the old gateway, or an `agy-byom mcp` started by Antigravity) is
// locked on Windows and fails with EPERM/EBUSY; it is removed on a later
// install, so that is not a reason to abort this one.
function removeOldBinaries(binDir, rm = fs.rmSync) {
  for (const f of fs.readdirSync(binDir)) {
    if (!f.startsWith('agy-byom.exe.old')) continue;
    try { rm(path.join(binDir, f), { force: true }); } catch { /* still in use */ }
  }
}

// Last-resort fallback called by swapIn only if renaming agy-byom.exe fails.
// Avoids killing `agy-byom mcp` during normal updates because Windows allows
// renaming a running executable aside.
function killRunning() {
  spawnSync('taskkill', ['/IM', 'agy-byom.exe', '/F'], { stdio: 'ignore' });
}

// Downloads, verifies and places the release binary. Returns its path.
async function installBinary(opts) {
  const { platform, arch, env, binDir, version, log } = opts;
  const fetchFn = opts.fetchFn || fetch;
  const asset = assetName(platform, arch);
  const { base, tag } = releaseBase(version, env);
  fs.mkdirSync(binDir, { recursive: true });
  const dest = path.join(binDir, binaryName(platform));
  // Download next to the destination, not into the temp dir: one rename, no
  // executable parked in the temp directory.
  const tmp = path.join(binDir, `${binaryName(platform)}.download`);
  log(`==> Installing agy-byom (${tag}, ${platform}/${arch})...`);
  try {
    await download(fetchFn, `${base}/${asset}`, tmp);
    if (env.AGY_BYOM_SKIP_CHECKSUM === '1') {
      log('WARNING: AGY_BYOM_SKIP_CHECKSUM=1 - the binary is installed WITHOUT an integrity check.');
    } else {
      let sums;
      try {
        const res = await fetchFn(`${base}/SHA256SUMS.txt`, { redirect: 'follow' });
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        sums = await res.text();
      } catch (err) {
        throw new Error(`Could not download SHA256SUMS.txt (${err.message}) - refusing to install an unverified binary. Set AGY_BYOM_SKIP_CHECKSUM=1 to skip verification (not recommended).`);
      }
      const expected = parseSums(sums, asset);
      if (!expected) throw new Error(`No checksum entry for ${asset} in SHA256SUMS.txt - refusing to install an unverified binary.`);
      const actual = await sha256File(tmp);
      if (actual !== expected) throw new Error(`Checksum mismatch for ${asset} - aborting.`);
      log('Checksum verified');
    }
    fs.chmodSync(tmp, 0o755);
    swapIn(tmp, dest, platform, opts.kill || killRunning);
  } finally {
    fs.rmSync(tmp, { force: true });
  }
  if (platform === 'win32') removeOldBinaries(binDir);
  log(`Installed release binary: ${dest}`);
  return dest;
}

// The same follow-up steps as get.sh / get.cmd.
// restart: quit Antigravity normally and reopen it so it loads the new config
// (it only reads the shell hook at start). Skipped with --no-restart; the
// binary itself does nothing when Antigravity is not running.
function runSetup(bin, run, log, { restart = true } = {}) {
  const steps = [
    ['==> Installing background service & Antigravity integration...', ['install', '--sync'], true],
    ['==> Installing BYOM Studio plugin...', ['install-plugin'], true],
    ['==> Checking and repairing...', ['fix'], false], // older pinned binaries have no `fix`; that is fine
    ['==> Running diagnostics...', ['doctor'], false],
  ];
  if (restart) steps.push(['==> Reloading Antigravity so it picks up your models...', ['restart-antigravity', '--yes'], false]);
  for (const [title, args, fatal] of steps) {
    log(title);
    const status = run(bin, args);
    if (status !== 0 && fatal) return status;
  }
  return 0;
}

module.exports = { installBinary, runSetup, releaseBase, swapIn, removeOldBinaries };
