#!/usr/bin/env node
'use strict';
const os = require('node:os');
const path = require('node:path');
const fs = require('node:fs');
const { spawnSync } = require('node:child_process');
const { defaultBinDir, binaryName } = require('../lib/platform');
const { installBinary, runSetup } = require('../lib/install');
const { ensureOnPath } = require('../lib/path');
const pkg = require('../package.json');

const { env } = process;

const HELP = `agy-byom installer (npm)

  npx -y agy-byom@latest install [--binary-only]   Download, verify and install agy-byom, then set up the service,
                                                    Antigravity integration and the BYOM Studio plugin
                                                    (on Windows PowerShell, use npx.cmd instead of npx)
  agy-byom <command> ...                           Any other command runs the installed agy-byom binary

  --binary-only   Only download and verify the binary; skip the service, integration and plugin setup
  --no-restart    Do not quit and reopen Antigravity afterwards (by default a running Antigravity is
                  closed normally and reopened so it loads your models)

Environment:
  AGY_BYOM_VERSION=vX.Y.Z   Install a specific release (default: the release matching this package)
  AGY_BYOM_BIN_DIR=<dir>    Install directory (default: ~/.local/bin, %LOCALAPPDATA%\\agy-byom\\bin on Windows)
  AGY_BYOM_SKIP_CHECKSUM=1  Skip SHA-256 verification (not recommended)
  AGY_BYOM_NO_MODIFY_PATH=1 Do not add the install directory to your PATH
`;

function printNextSteps(log, pathResult, binDir) {
  log('\nReady!');
  if (pathResult && pathResult.status === 'added') {
    log(`  PATH: added ${binDir} (${pathResult.detail}). Open a new terminal to use \`agy-byom\` directly.`);
  } else if (pathResult && pathResult.status === 'failed') {
    log(`  PATH: could not update it (${pathResult.detail}). Add ${binDir} to PATH yourself to run \`agy-byom\` from a terminal.`);
  } else if (pathResult && pathResult.status === 'skipped') {
    log(`  PATH: left alone (${pathResult.detail}). Add ${binDir} to PATH to run \`agy-byom\` from a terminal.`);
  }
  log('Next:');
  if (process.platform === 'android') {
    log('  - Add a provider: `agy-byom presets`, then `agy-byom add-provider --help`.');
    log('  - Run the gateway in its own Termux session: `agy-byom serve`.');
    log('  - In another session: `agy-byom agy` (needs an agy CLI that runs on Termux).');
    return;
  }
  log('  - No provider yet? `agy-byom presets` lists ready-made ones, `agy-byom add-provider --help` shows how to add yours (or use BYOM Studio inside Antigravity).');
  log('  - Plain `agy` in a terminal needs the gateway environment: start it with `agy-byom agy`.');
  log('  - Check anytime that your models show up: `agy-byom verify`. Something wrong: `agy-byom fix`, then `agy-byom report`.');
  log('  - Antigravity was reopened for you if it was running; if you passed --no-restart, quit it completely and reopen it.');
}

function run(bin, args) {
  const r = spawnSync(bin, args, { stdio: 'inherit' });
  if (r.error) {
    console.error(`Could not run ${bin}: ${r.error.message}`);
    return 1;
  }
  return r.status === null ? 1 : r.status;
}

async function main(argv) {
  const [cmd, ...rest] = argv;
  const platform = process.platform;
  const binDir = defaultBinDir(platform, env, os.homedir());
  const installed = path.join(binDir, binaryName(platform));

  if (!cmd || cmd === '-h' || cmd === '--help') {
    process.stdout.write(HELP);
    return 0;
  }
  if (cmd === 'install') {
    const unknown = rest.filter((a) => a !== '--binary-only' && a !== '--no-restart');
    if (unknown.length) {
      console.error(`Unknown option: ${unknown[0]}\n\n${HELP}`);
      return 2;
    }
    const bin = await installBinary({ platform, arch: process.arch, env, binDir, version: pkg.version, log: console.log });
    const binaryOnly = rest.includes('--binary-only');
    const pathResult = binaryOnly ? null : ensureOnPath({ platform, vars: env, binDir });
    if (binaryOnly) return 0;
    const status = runSetup(bin, run, console.log, { restart: platform !== 'android' && !rest.includes('--no-restart') });
    if (status === 0) printNextSteps(console.log, pathResult, binDir);
    return status;
  }
  if (!fs.existsSync(installed)) {
    console.error(`agy-byom is not installed yet (looked for ${installed}).\nRun: npx -y agy-byom@latest install`);
    return 1;
  }
  return run(installed, argv);
}

main(process.argv.slice(2)).then(
  (code) => process.exit(code),
  (err) => {
    console.error(`Error: ${err.message}`);
    process.exit(1);
  },
);
