// postinstall for the meguri npm package.
//
// Downloads the prebuilt Go binary for this platform from GitHub Releases.
// Best-effort by design: if the download fails here (offline, blocked
// network, npm running with --ignore-scripts, ...), the install still
// succeeds and `meguri` downloads the binary on first run instead
// (see npm/run.js). Set MEGURI_POSTINSTALL_STRICT=1 to fail the install
// on download errors (used by CI).
'use strict';

const { ensureBinary } = require('./lib/download');

ensureBinary()
  .then(() => {
    // ensureBinary already logs what it did.
  })
  .catch((err) => {
    if (process.env.MEGURI_POSTINSTALL_STRICT === '1') {
      // eslint-disable-next-line no-console
      console.error(`meguri postinstall: ${err.message}`);
      process.exit(1);
    }
    // eslint-disable-next-line no-console
    console.warn(
      'meguri postinstall: could not download the prebuilt binary now — ' +
        'it will be downloaded automatically the first time you run `meguri`.\n' +
        `  (${err.message})`,
    );
    process.exit(0);
  });
