#!/usr/bin/env node
// The `meguri` command installed by `npm install -g meguri`.
//
// Node is only the launcher here: it makes sure the prebuilt Go binary is
// present (downloading it on first run if postinstall was skipped or
// blocked — newer npm setups can block postinstall scripts), then hands
// over to the binary with the same arguments, stdio, signals and exit code.
// No Node runtime runs while Meguri itself is running.
'use strict';

const { ensureBinary, spawn } = require('./lib/download');

async function main() {
  let bin;
  try {
    bin = await ensureBinary();
  } catch (err) {
    // eslint-disable-next-line no-console
    console.error(`meguri: ${err.message}`);
    process.exit(1);
  }

  const child = spawn(bin, process.argv.slice(2), { stdio: 'inherit' });

  // Forward signals so Ctrl+C / termination reaches the server.
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
    process.on(sig, () => {
      if (!child.killed) child.kill(sig);
    });
  }

  child.on('error', (err) => {
    // eslint-disable-next-line no-console
    console.error(`meguri: failed to start the binary (${bin}): ${err.message}`);
    process.exit(1);
  });
  child.on('exit', (code, signal) => {
    if (signal) {
      // Terminated by a signal: exit with the conventional 128 + signal
      // code so shells and scripts see the failure.
      process.kill(process.pid, signal);
      return;
    }
    process.exit(code === null ? 1 : code);
  });
}

main();
