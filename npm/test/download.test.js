// Tests for the meguri npm wrapper (no dependencies, node:test only).
// Run: npm test   (or: node --test npm/test/)
//
// The integration tests serve a fake release (a tiny shell script packed
// as meguri_<version>_linux_amd64.tar.gz + SHA256SUMS.txt) from a local
// HTTP server and point the wrapper at it with MEGURI_DOWNLOAD_BASE_URL
// and MEGURI_BIN_DIR, so no network and no npm publish are needed.
'use strict';

const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { execFileSync, execSync, spawn } = require('node:child_process');
const test = require('node:test');

// Async spawn helper. spawnSync must NOT be used against the in-process
// fake release server: it blocks this process's event loop, so the server
// can never answer and the child waits forever.
function runNodeAsync(args, env) {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, args, { env });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (d) => {
      stdout += d;
    });
    child.stderr.on('data', (d) => {
      stderr += d;
    });
    child.on('error', reject);
    child.on('close', (code) => resolve({ status: code, stdout, stderr }));
  });
}

const {
  packageVersion,
  detectPlatform,
  assetName,
  ensureBinary,
  extractArchive,
  downloadBinary,
} = require('../lib/download');

const REPO_ROOT = path.join(__dirname, '..', '..');
const RUN_JS = path.join(REPO_ROOT, 'npm', 'run.js');
const INSTALL_JS = path.join(REPO_ROOT, 'npm', 'install.js');

function withEnv(env, fn) {
  const saved = {};
  for (const key of Object.keys(env)) {
    saved[key] = process.env[key];
    if (env[key] === undefined) delete process.env[key];
    else process.env[key] = env[key];
  }
  try {
    return fn();
  } finally {
    for (const key of Object.keys(env)) {
      if (saved[key] === undefined) delete process.env[key];
      else process.env[key] = saved[key];
    }
  }
}

test('package version is 0.3.1', () => {
  assert.equal(packageVersion(), '0.3.1');
});

test('detectPlatform maps Node platform/arch to release targets', () => {
  const noAndroid = { env: {}, existsSync: () => false };
  assert.deepEqual(
    detectPlatform({ platform: 'darwin', arch: 'x64', ...noAndroid }),
    { platform: 'darwin', arch: 'amd64' },
  );
  assert.deepEqual(
    detectPlatform({ platform: 'darwin', arch: 'arm64', ...noAndroid }),
    { platform: 'darwin', arch: 'arm64' },
  );
  assert.deepEqual(
    detectPlatform({ platform: 'win32', arch: 'arm64', ...noAndroid }),
    { platform: 'windows', arch: 'arm64' },
  );
  assert.deepEqual(
    detectPlatform({ platform: 'linux', arch: 'x64', ...noAndroid }),
    { platform: 'linux', arch: 'amd64' },
  );
  assert.deepEqual(
    detectPlatform({ platform: 'linux', arch: 'arm64', ...noAndroid }),
    { platform: 'linux', arch: 'arm64' },
  );
  // Termux / Android is reported as linux by Node.
  assert.deepEqual(
    detectPlatform({
      platform: 'linux',
      arch: 'arm64',
      env: { TERMUX_VERSION: '0.118.0' },
      existsSync: () => false,
    }),
    { platform: 'android', arch: 'arm64' },
  );
  assert.deepEqual(
    detectPlatform({
      platform: 'linux',
      arch: 'arm64',
      env: {},
      existsSync: (p) => p === '/system/build.prop',
    }),
    { platform: 'android', arch: 'arm64' },
  );
  // Explicit override wins (e.g. Termux user who wants the Linux binary).
  assert.deepEqual(
    detectPlatform({
      platform: 'linux',
      arch: 'arm64',
      env: { TERMUX_VERSION: '0.118.0', MEGURI_PLATFORM: 'linux' },
      existsSync: () => false,
    }),
    { platform: 'linux', arch: 'arm64' },
  );
});

test('detectPlatform rejects unsupported arch/platform', () => {
  const noAndroid = { env: {}, existsSync: () => false };
  assert.throws(
    () => detectPlatform({ platform: 'linux', arch: 'riscv64', ...noAndroid }),
    /unsupported CPU architecture/,
  );
  assert.throws(
    () => detectPlatform({ platform: 'freebsd', arch: 'x64', ...noAndroid }),
    /unsupported platform/,
  );
  assert.throws(
    () =>
      detectPlatform({
        platform: 'linux',
        arch: 'x64',
        env: { ANDROID_ROOT: '/system' },
        existsSync: () => false,
      }),
    /arm64 only/,
  );
});

test('assetName uses .zip on Windows and .tar.gz elsewhere', () => {
  assert.equal(assetName('0.3.1', { platform: 'linux', arch: 'amd64' }), 'meguri_0.3.1_linux_amd64.tar.gz');
  assert.equal(assetName('0.3.1', { platform: 'android', arch: 'arm64' }), 'meguri_0.3.1_android_arm64.tar.gz');
  assert.equal(assetName('0.3.1', { platform: 'darwin', arch: 'arm64' }), 'meguri_0.3.1_darwin_arm64.tar.gz');
  assert.equal(assetName('0.3.1', { platform: 'windows', arch: 'amd64' }), 'meguri_0.3.1_windows_amd64.zip');
});

// --- Fake release server -------------------------------------------------

function makeFakeRelease(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'meguri-npm-test-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));

  // Fake "binary": a shell script that echoes its arguments.
  const srcDir = path.join(dir, 'src');
  fs.mkdirSync(srcDir);
  const script = '#!/bin/sh\necho "meguri-fake 0.3.1 args: $@"\n';
  fs.writeFileSync(path.join(srcDir, 'meguri'), script, { mode: 0o755 });

  const version = packageVersion();
  const target = detectPlatform({ env: {}, existsSync: () => false });
  const asset = assetName(version, target);
  const archivePath = path.join(dir, asset);
  execSync(`tar -czf ${JSON.stringify(archivePath)} -C ${JSON.stringify(srcDir)} meguri`);
  const archiveBytes = fs.readFileSync(archivePath);
  const sum = crypto.createHash('sha256').update(archiveBytes).digest('hex');
  const sums = `${sum}  ${asset}\n`;

  let mode = 'ok'; // 'ok' | 'bad-checksum' | 'no-checksums'
  const server = http.createServer((req, res) => {
    if (req.url === `/${asset}`) {
      res.writeHead(200, { 'Content-Type': 'application/gzip' });
      res.end(archiveBytes);
    } else if (req.url === '/SHA256SUMS.txt') {
      if (mode === 'no-checksums') {
        res.writeHead(404);
        res.end('not found');
      } else if (mode === 'bad-checksum') {
        res.writeHead(200, { 'Content-Type': 'text/plain' });
        res.end(`${'0'.repeat(64)}  ${asset}\n`);
      } else {
        res.writeHead(200, { 'Content-Type': 'text/plain' });
        res.end(sums);
      }
    } else {
      res.writeHead(404);
      res.end('not found');
    }
  });
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const baseURL = `http://127.0.0.1:${server.address().port}`;
      t.after(() => server.close());
      resolve({
        dir,
        asset,
        baseURL,
        setMode: (m) => {
          mode = m;
        },
      });
    });
  });
}

test('ensureBinary downloads, verifies and extracts the binary', async (t) => {
  const fake = await makeFakeRelease(t);
  const binDir = path.join(fake.dir, 'bin');
  const bin = await withEnv(
    { MEGURI_BIN_DIR: binDir, MEGURI_DOWNLOAD_BASE_URL: fake.baseURL },
    () => ensureBinary(),
  );
  assert.equal(bin, path.join(binDir, 'meguri'));
  assert.equal(fs.readFileSync(path.join(binDir, '.meguri.version'), 'utf8').trim(), '0.3.1');
  assert.ok(fs.statSync(bin).mode & 0o111, 'binary must be executable');
  const out = execFileSync(bin, ['--version'], { encoding: 'utf8' });
  assert.match(out, /meguri-fake 0\.3\.1 args: --version/);
  // Second call reuses the installed binary (no re-download).
  const again = await withEnv(
    { MEGURI_BIN_DIR: binDir, MEGURI_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1' },
    () => ensureBinary(),
  );
  assert.equal(again, bin);
});

test('ensureBinary refuses a bad checksum and a missing checksum file', async (t) => {
  const fake = await makeFakeRelease(t);
  fake.setMode('bad-checksum');
  await assert.rejects(
    withEnv(
      {
        MEGURI_BIN_DIR: path.join(fake.dir, 'bin-bad'),
        MEGURI_DOWNLOAD_BASE_URL: fake.baseURL,
      },
      () => ensureBinary(),
    ),
    /checksum mismatch/,
  );
  fake.setMode('no-checksums');
  await assert.rejects(
    withEnv(
      {
        MEGURI_BIN_DIR: path.join(fake.dir, 'bin-nock'),
        MEGURI_DOWNLOAD_BASE_URL: fake.baseURL,
      },
      () => ensureBinary(),
    ),
    /unverified binary/,
  );
});

test('run.js downloads on first run and forwards args + exit code', async (t) => {
  const fake = await makeFakeRelease(t);
  const binDir = path.join(fake.dir, 'bin-run');
  const res = await runNodeAsync([RUN_JS, '--version'], {
    ...process.env,
    MEGURI_BIN_DIR: binDir,
    MEGURI_DOWNLOAD_BASE_URL: fake.baseURL,
  });
  assert.equal(res.status, 0, res.stderr);
  assert.match(res.stdout, /meguri-fake 0\.3\.1 args: --version/);
  assert.ok(fs.existsSync(path.join(binDir, 'meguri')));
});

test('install.js (postinstall) warns and exits 0 when the download fails', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'meguri-npm-test-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const res = await runNodeAsync([INSTALL_JS], {
    ...process.env,
    MEGURI_BIN_DIR: path.join(dir, 'bin'),
    MEGURI_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1',
  });
  assert.equal(res.status, 0, res.stderr);
  assert.match(res.stderr + res.stdout, /will be downloaded automatically the first time/);
});

test('install.js exits 1 in strict mode when the download fails', async (t) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'meguri-npm-test-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const res = await runNodeAsync([INSTALL_JS], {
    ...process.env,
    MEGURI_BIN_DIR: path.join(dir, 'bin'),
    MEGURI_DOWNLOAD_BASE_URL: 'http://127.0.0.1:1',
    MEGURI_POSTINSTALL_STRICT: '1',
  });
  assert.equal(res.status, 1, res.stdout + res.stderr);
});

// --- Windows .zip (Gap 4) -------------------------------------------------
//
// The release asset for Windows is a real .zip (meguri.exe inside).
// GNU tar cannot read .zip, so extractArchive must fall through to
// `unzip` (or PowerShell on real Windows). These tests build a real
// .zip with Python's zipfile (no new dependency) and prove the
// Windows path end to end on Linux; the PowerShell branch itself can
// only run on Windows and is covered by the CI test job instead.

function makeWindowsZip(t, fixtureBytes) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'meguri-npm-zip-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const zipPath = path.join(dir, 'meguri_0.3.1_windows_amd64.zip');
  const fixturePath = path.join(dir, 'meguri.exe.fixture');
  fs.writeFileSync(fixturePath, fixtureBytes);
  execSync(
    `python3 -c "import zipfile,sys; zipfile.ZipFile(sys.argv[1],'w',zipfile.ZIP_DEFLATED).write(sys.argv[2],'meguri.exe')" ${JSON.stringify(zipPath)} ${JSON.stringify(fixturePath)}`,
  );
  return { dir, zipPath };
}

test('extractArchive unpacks a real Windows .zip (tar fails, unzip saves it)', (t) => {
  const fixture = Buffer.from('MZ-fake-meguri.exe-bytes-0123456789');
  const { dir, zipPath } = makeWindowsZip(t, fixture);
  const dest = path.join(dir, 'out');
  fs.mkdirSync(dest);
  extractArchive(zipPath, dest, { platform: 'windows', arch: 'amd64' });
  const got = fs.readFileSync(path.join(dest, 'meguri.exe'));
  assert.deepEqual(got, fixture);
});

test('downloadBinary installs the Windows .zip asset end to end', async (t) => {
  const fixture = Buffer.from('MZ-fake-meguri.exe-bytes-0123456789');
  const { dir, zipPath } = makeWindowsZip(t, fixture);
  const zipBytes = fs.readFileSync(zipPath);
  const sum = crypto.createHash('sha256').update(zipBytes).digest('hex');
  const asset = 'meguri_0.3.1_windows_amd64.zip';
  const server = http.createServer((req, res) => {
    if (req.url === `/${asset}`) {
      res.writeHead(200, { 'Content-Type': 'application/zip' });
      res.end(zipBytes);
    } else if (req.url === '/SHA256SUMS.txt') {
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      res.end(`${sum}  ${asset}\n`);
    } else {
      res.writeHead(404);
      res.end('not found');
    }
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  t.after(() => server.close());
  const baseURL = `http://127.0.0.1:${server.address().port}`;
  const binDir = path.join(dir, 'bin');
  const bin = await withEnv(
    {
      MEGURI_PLATFORM: 'windows',
      MEGURI_BIN_DIR: binDir,
      MEGURI_DOWNLOAD_BASE_URL: baseURL,
    },
    () => downloadBinary(),
  );
  assert.equal(bin, path.join(binDir, 'meguri.exe'));
  assert.deepEqual(fs.readFileSync(bin), fixture);
  assert.equal(
    fs.readFileSync(path.join(binDir, '.meguri.exe.version'), 'utf8').trim(),
    '0.3.1',
  );
});
