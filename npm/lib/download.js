// Shared download logic for the meguri npm wrapper.
//
// The npm package ships NO Go binary and NO dependencies: it downloads the
// prebuilt Go binary for the user's platform from GitHub Releases, verifies
// its SHA-256 checksum, and runs it. Node is only the installer/launcher —
// no Node runtime runs while Meguri itself is running.
//
// Two entry points share this module:
//   - npm/install.js  (postinstall, best-effort: never fails `npm install`)
//   - npm/run.js      (the `meguri` bin: downloads on first run as a
//                      fallback, for npm setups that block postinstall)
//
// Environment overrides (advanced / testing):
//   MEGURI_DOWNLOAD_BASE_URL  base URL for releases, e.g.
//     https://github.com/21xthSerenade/meguri/releases/download/v0.3.0
//     (default; point it at a mirror or a local test server)
//   MEGURI_BIN_DIR            directory to store the downloaded binary
//                             (default: <package>/bin, or ~/.cache/meguri
//                             when the package dir is not writable)
//   MEGURI_BINARY_PATH        use this binary instead of downloading
//   MEGURI_PLATFORM / MEGURI_ARCH
//                             force a platform/arch, e.g. MEGURI_PLATFORM=linux
//                             on Termux to use the Linux binary instead of
//                             the Android one
//   MEGURI_SKIP_DOWNLOAD=1    never download; fail if no binary is present
'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const https = require('node:https');
const os = require('node:os');
const path = require('node:path');
const { spawn, spawnSync } = require('node:child_process');

const REPO = '21xthSerenade/meguri';

// Version of the prebuilt binary this wrapper installs. Read from the
// package.json next to this wrapper so a version bump needs one edit.
function packageVersion() {
  try {
    const pkg = JSON.parse(
      fs.readFileSync(path.join(__dirname, '..', '..', 'package.json'), 'utf8'),
    );
    if (typeof pkg.version === 'string' && pkg.version.trim() !== '') {
      return pkg.version.trim();
    }
  } catch {
    // Fall through to the hardcoded fallback.
  }
  return '0.3.0';
}

function packageRoot() {
  return path.join(__dirname, '..', '..');
}

function binaryName(platform) {
  return platform === 'windows' ? 'meguri.exe' : 'meguri';
}

// Detect the release platform/arch for this machine.
//
// Node reports Termux/Android as platform "linux", so Android is detected
// separately: ANDROID_ROOT / TERMUX_VERSION env vars, or /system/build.prop.
// A Go linux/arm64 static binary also runs under Termux, so users can force
// MEGURI_PLATFORM=linux if they prefer it.
function detectPlatform(opts = {}) {
  const platform = opts.platform || process.platform;
  const arch = opts.arch || process.arch;
  const env = opts.env || process.env;
  const existsSync = opts.existsSync || fs.existsSync;

  let releaseArch;
  if (arch === 'x64') releaseArch = 'amd64';
  else if (arch === 'arm64') releaseArch = 'arm64';
  else {
    throw new Error(
      `meguri: unsupported CPU architecture "${arch}" (only x64 and arm64 have prebuilt binaries). ` +
        'Build from source instead: go install github.com/21xthSerenade/meguri/cmd/meguri@v0.3.0',
    );
  }

  const forced = (env.MEGURI_PLATFORM || '').trim().toLowerCase();
  if (forced !== '') {
    if (!['linux', 'darwin', 'windows', 'android'].includes(forced)) {
      throw new Error(
        `meguri: unsupported MEGURI_PLATFORM "${forced}" (want linux, darwin, windows or android)`,
      );
    }
    if (forced === 'android' && releaseArch !== 'arm64') {
      throw new Error(
        'meguri: the Android prebuilt binary is arm64 only; use MEGURI_PLATFORM=linux on an x64 Android device, or build from source.',
      );
    }
    return { platform: forced, arch: releaseArch };
  }

  if (platform === 'darwin') return { platform: 'darwin', arch: releaseArch };
  if (platform === 'win32') return { platform: 'windows', arch: releaseArch };
  if (platform === 'linux') {
    const isAndroid =
      Boolean(env.ANDROID_ROOT) ||
      Boolean(env.TERMUX_VERSION) ||
      existsSync('/system/build.prop');
    if (isAndroid) {
      if (releaseArch !== 'arm64') {
        throw new Error(
          'meguri: the Android prebuilt binary is arm64 only; use MEGURI_PLATFORM=linux on an x64 Android device, or build from source.',
        );
      }
      return { platform: 'android', arch: 'arm64' };
    }
    return { platform: 'linux', arch: releaseArch };
  }
  throw new Error(
    `meguri: unsupported platform "${platform}" (only Linux, macOS, Windows and Android arm64 have prebuilt binaries). ` +
      'Build from source instead: go install github.com/21xthSerenade/meguri/cmd/meguri@v0.3.0',
  );
}

function assetName(version, target) {
  const ext = target.platform === 'windows' ? 'zip' : 'tar.gz';
  return `meguri_${version}_${target.platform}_${target.arch}.${ext}`;
}

function downloadBaseURL(version) {
  const base = (process.env.MEGURI_DOWNLOAD_BASE_URL || '').trim();
  if (base !== '') return base.replace(/\/+$/, '');
  return `https://github.com/${REPO}/releases/download/v${version}`;
}

// Follow up to 5 redirects (GitHub release URLs redirect to object storage).
function fetchToFile(url, destPath, redirectsLeft = 5) {
  return new Promise((resolve, reject) => {
    const lib = url.startsWith('https://') ? https : http;
    const req = lib.get(
      url,
      { headers: { 'User-Agent': 'meguri-npm-wrapper' } },
      (res) => {
        if (
          res.statusCode >= 300 &&
          res.statusCode < 400 &&
          res.headers.location
        ) {
          res.resume();
          if (redirectsLeft <= 0) {
            reject(new Error(`meguri: too many redirects downloading ${url}`));
            return;
          }
          const next = new URL(res.headers.location, url).toString();
          fetchToFile(next, destPath, redirectsLeft - 1).then(resolve, reject);
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(
            new Error(
              `meguri: download failed (${res.statusCode}) for ${url}. ` +
                'The release for this platform may not exist yet — check https://github.com/21xthSerenade/meguri/releases',
            ),
          );
          return;
        }
        const out = fs.createWriteStream(destPath);
        res.pipe(out);
        out.on('finish', () => out.close(resolve));
        out.on('error', (err) => {
          fs.unlink(destPath, () => {});
          reject(err);
        });
      },
    );
    req.on('error', reject);
  });
}

function fetchText(url) {
  return new Promise((resolve, reject) => {
    const lib = url.startsWith('https://') ? https : http;
    const req = lib.get(
      url,
      { headers: { 'User-Agent': 'meguri-npm-wrapper' } },
      (res) => {
        if (
          res.statusCode >= 300 &&
          res.statusCode < 400 &&
          res.headers.location
        ) {
          res.resume();
          fetchText(new URL(res.headers.location, url).toString()).then(
            resolve,
            reject,
          );
          return;
        }
        if (res.statusCode !== 200) {
          res.resume();
          reject(
            new Error(`meguri: checksum file not available (${res.statusCode}) for ${url}`),
          );
          return;
        }
        let body = '';
        res.setEncoding('utf8');
        res.on('data', (chunk) => {
          body += chunk;
        });
        res.on('end', () => resolve(body));
        res.on('error', reject);
      },
    );
    req.on('error', reject);
  });
}

function sha256File(filePath) {
  return new Promise((resolve, reject) => {
    const hash = crypto.createHash('sha256');
    const stream = fs.createReadStream(filePath);
    stream.on('data', (chunk) => hash.update(chunk));
    stream.on('end', () => resolve(hash.digest('hex')));
    stream.on('error', reject);
  });
}

// Verify the downloaded archive against SHA256SUMS.txt from the same
// release. Fail closed: no checksum file, no install.
async function verifyChecksum(baseURL, asset, archivePath) {
  const sumsURL = `${baseURL}/SHA256SUMS.txt`;
  let sums;
  try {
    sums = await fetchText(sumsURL);
  } catch (err) {
    throw new Error(
      `meguri: refusing to install an unverified binary — could not fetch the checksum file (${err.message}). ` +
        'Check your network, or download the binary directly from https://github.com/21xthSerenade/meguri/releases',
    );
  }
  let expected = null;
  for (const line of sums.split('\n')) {
    const m = line.trim().match(/^([0-9a-f]{64})\s+\*?(.+)$/);
    if (m && m[2].trim() === asset) expected = m[1];
  }
  if (!expected) {
    throw new Error(
      `meguri: refusing to install an unverified binary — no SHA-256 entry for ${asset} in SHA256SUMS.txt`,
    );
  }
  const actual = await sha256File(archivePath);
  if (actual !== expected) {
    throw new Error(
      `meguri: checksum mismatch for ${asset} (expected ${expected}, got ${actual}) — refusing to install. Delete the download and try again, or download the binary directly from https://github.com/21xthSerenade/meguri/releases`,
    );
  }
}

function runCommand(cmd, args, opts = {}) {
  const result = spawnSync(cmd, args, { stdio: 'pipe', encoding: 'utf8', ...opts });
  if (result.error) {
    const err = new Error(`meguri: failed to run ${cmd}: ${result.error.message}`);
    err.code = result.error.code;
    throw err;
  }
  if (result.status !== 0) {
    throw new Error(
      `meguri: ${cmd} ${args.join(' ')} failed (exit ${result.status}): ${(result.stderr || result.stdout || '').trim()}`,
    );
  }
  return result;
}

// Extract the archive into destDir. Uses the system `tar` (present on
// macOS, Linux and Termux; Windows 10+ ships bsdtar, which reads .zip)
// and falls back to `unzip` and then PowerShell Expand-Archive for
// .zip on Windows. GNU tar cannot read .zip, so the unzip fallback is
// what makes the Windows path work on Linux/macOS too (and is what the
// test suite exercises there); on real Windows tar.exe handles it first.
function extractArchive(archivePath, destDir, target) {
  const bin = binaryName(target.platform);
  if (target.platform === 'windows') {
    try {
      runCommand('tar', ['-xf', archivePath, '-C', destDir]);
      if (fs.existsSync(path.join(destDir, bin))) return;
    } catch {
      // Fall through to unzip, then PowerShell.
    }
    try {
      runCommand('unzip', ['-o', '-q', archivePath, '-d', destDir]);
      if (fs.existsSync(path.join(destDir, bin))) return;
    } catch {
      // Fall through to PowerShell.
    }
    runCommand('powershell', [
      '-NoProfile',
      '-NonInteractive',
      '-Command',
      `Expand-Archive -LiteralPath '${archivePath}' -DestinationPath '${destDir}' -Force`,
    ]);
    if (!fs.existsSync(path.join(destDir, bin))) {
      throw new Error(
        `meguri: extracted the Windows archive but ${bin} is not inside it — the release asset may be broken; report it at https://github.com/21xthSerenade/meguri/issues`,
      );
    }
    return;
  }
  try {
    runCommand('tar', ['-xzf', archivePath, '-C', destDir]);
  } catch (err) {
    if (err.code === 'ENOENT') {
      throw new Error(
        'meguri: `tar` is not installed, and it is needed to unpack the prebuilt binary. ' +
          'Install tar (e.g. `pkg install tar` on Termux, it is preinstalled on macOS and most Linux distros), ' +
          'or download the binary directly from https://github.com/21xthSerenade/meguri/releases',
      );
    }
    throw err;
  }
  if (!fs.existsSync(path.join(destDir, bin))) {
    throw new Error(
      `meguri: extracted the archive but ${bin} is not inside it — the release asset may be broken; report it at https://github.com/21xthSerenade/meguri/issues`,
    );
  }
}

// Where the downloaded binary lives. The package dir first; if it is not
// writable (e.g. a global install owned by another user), ~/.cache/meguri.
function binDir() {
  const forced = (process.env.MEGURI_BIN_DIR || '').trim();
  if (forced !== '') return forced;
  const preferred = path.join(packageRoot(), 'bin');
  try {
    fs.mkdirSync(preferred, { recursive: true });
    fs.accessSync(preferred, fs.constants.W_OK);
    return preferred;
  } catch {
    const fallback = path.join(os.homedir(), '.cache', 'meguri', packageVersion(), 'bin');
    fs.mkdirSync(fallback, { recursive: true });
    return fallback;
  }
}

function binaryPath() {
  const forced = (process.env.MEGURI_BINARY_PATH || '').trim();
  if (forced !== '') return forced;
  const target = detectPlatform();
  return path.join(binDir(), binaryName(target.platform));
}

function markerPath(dir, target) {
  return path.join(dir, `.${binaryName(target.platform)}.version`);
}

// Download + verify + extract the binary for this machine. Returns the
// absolute path of the ready-to-run binary.
async function downloadBinary() {
  const version = packageVersion();
  const target = detectPlatform();
  const asset = assetName(version, target);
  const baseURL = downloadBaseURL(version);
  const dir = binDir();
  fs.mkdirSync(dir, { recursive: true });
  const bin = path.join(dir, binaryName(target.platform));
  const tmpArchive = path.join(
    dir,
    `.${asset}.download-${process.pid}-${Date.now()}`,
  );
  try {
    // eslint-disable-next-line no-console
    console.log(`meguri: downloading ${asset} from ${baseURL} ...`);
    await fetchToFile(`${baseURL}/${asset}`, tmpArchive);
    await verifyChecksum(baseURL, asset, tmpArchive);
    extractArchive(tmpArchive, dir, target);
    if (target.platform !== 'windows') {
      fs.chmodSync(bin, 0o755);
    }
    fs.writeFileSync(markerPath(dir, target), `${version}\n`);
    // eslint-disable-next-line no-console
    console.log(`meguri: installed the prebuilt binary to ${bin}`);
    return bin;
  } finally {
    fs.unlink(tmpArchive, () => {});
  }
}

function installedVersion(dir, target) {
  try {
    return fs.readFileSync(markerPath(dir, target), 'utf8').trim();
  } catch {
    return null;
  }
}

// Return the path of a usable binary, downloading it first if needed.
// Throws if downloads are disabled (MEGURI_SKIP_DOWNLOAD=1) and no binary
// is present, or if the download fails.
async function ensureBinary() {
  const forced = (process.env.MEGURI_BINARY_PATH || '').trim();
  if (forced !== '') {
    if (!fs.existsSync(forced)) {
      throw new Error(`meguri: MEGURI_BINARY_PATH is set but not found: ${forced}`);
    }
    return forced;
  }
  const version = packageVersion();
  const target = detectPlatform();
  const dir = binDir();
  const bin = path.join(dir, binaryName(target.platform));
  const current = fs.existsSync(bin) ? installedVersion(dir, target) : null;
  if (current === version && fs.existsSync(bin)) return bin;
  if (current !== null && current !== version && fs.existsSync(bin)) {
    // eslint-disable-next-line no-console
    console.log(`meguri: installed binary is ${current}, wrapper is ${version} — updating ...`);
  }
  if ((process.env.MEGURI_SKIP_DOWNLOAD || '').trim() === '1') {
    throw new Error(
      'meguri: no prebuilt binary is installed and MEGURI_SKIP_DOWNLOAD=1, so nothing was downloaded. ' +
        'Unset MEGURI_SKIP_DOWNLOAD and run `meguri` again, or download the binary from https://github.com/21xthSerenade/meguri/releases',
    );
  }
  return downloadBinary();
}

module.exports = {
  packageVersion,
  packageRoot,
  binaryName,
  detectPlatform,
  assetName,
  downloadBaseURL,
  binDir,
  binaryPath,
  ensureBinary,
  downloadBinary,
  verifyChecksum,
  extractArchive,
  spawn,
};
