#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import crypto from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const pkgVersion = (() => {
  try {
    const pkg = JSON.parse(fs.readFileSync(path.resolve(__dirname, '../package.json'), 'utf8'));
    return pkg.version || '2.1.0';
  } catch {
    return '2.1.0';
  }
})();

const REPO = process.env.NPUDASH_REPO || 'xingcanlee/npu-dashboard';
const RELEASE_BASE =
  process.env.NPUDASH_RELEASE_BASE ||
  `https://github.com/${REPO}/releases/latest/download`;

function platformKey() {
  const osMap = { win32: 'windows', linux: 'linux', darwin: 'darwin' };
  const archMap = { x64: 'amd64', arm64: 'arm64' };
  const goOS = osMap[process.platform];
  const goArch = archMap[process.arch];
  if (!goOS || !goArch) {
    throw new Error(`Unsupported platform: ${process.platform}/${process.arch}`);
  }
  return { goOS, goArch, isWin: process.platform === 'win32' };
}

function targetBinPath(isWin) {
  if (isWin) {
    const localAppData = process.env.LOCALAPPDATA || path.join(os.homedir(), 'AppData', 'Local');
    return path.join(localAppData, 'npudash', 'bin', 'npudash.exe');
  }
  return path.join(os.homedir(), '.local', 'bin', 'npudash');
}

function buildHeaders() {
  const headers = { 'User-Agent': `npudash-launcher/${pkgVersion}` };
  if (process.env.GITHUB_TOKEN) {
    headers.Authorization = `Bearer ${process.env.GITHUB_TOKEN}`;
  }
  return headers;
}

async function fetchBuffer(url) {
  const res = await fetch(url, { headers: buildHeaders(), redirect: 'follow' });
  if (!res.ok) {
    throw new Error(
      `Download failed (${res.status}) from ${url}. ` +
        `Ensure GitHub Releases exist for ${REPO}, set NPUDASH_RELEASE_BASE / NPUDASH_REPO, or build locally from source.`,
    );
  }
  return Buffer.from(await res.arrayBuffer());
}

function parseChecksumForAsset(checksumText, assetName) {
  for (const rawLine of checksumText.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    const match = line.match(/^([a-fA-F0-9]{64})\s+\*?(.+)$/);
    if (!match) continue;
    if (path.posix.basename(match[2].trim()) === assetName) {
      return match[1].toLowerCase();
    }
  }
  return '';
}

function verifyArchiveChecksum(buf, checksumText, assetName) {
  const expected = parseChecksumForAsset(checksumText, assetName);
  if (!expected) {
    throw new Error(`Checksum entry for ${assetName} not found in checksums.txt`);
  }
  const actual = crypto.createHash('sha256').update(buf).digest('hex').toLowerCase();
  if (actual !== expected) {
    throw new Error(`SHA-256 checksum mismatch for ${assetName}: expected ${expected}, got ${actual}`);
  }
}

function extractArchive(archivePath, outDir, isWin) {
  if (isWin) {
    const r = spawnSync(
      'powershell',
      ['-NoProfile', '-Command', `Expand-Archive -LiteralPath '${archivePath.replace(/'/g, "''")}' -DestinationPath '${outDir.replace(/'/g, "''")}' -Force`],
      { stdio: 'inherit' },
    );
    if (r.status !== 0) throw new Error('Failed to extract zip archive');
    return;
  }
  const r = spawnSync('tar', ['-xzf', archivePath, '-C', outDir], { stdio: 'inherit' });
  if (r.status !== 0) throw new Error('Failed to extract tar.gz archive');
}

function sleepSync(ms) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

function probeAndStopDaemon(binPath) {
  if (!fs.existsSync(binPath)) return false;
  let wasRunning = false;
  try {
    const st = spawnSync(binPath, ['status', '--json'], { encoding: 'utf8', timeout: 5000 });
    if (st.status === 0 && st.stdout) {
      const parsed = JSON.parse(st.stdout);
      if (parsed?.data?.running) {
        wasRunning = true;
      }
    }
  } catch {
    // Ignore probe errors during upgrade.
  }
  try {
    spawnSync(binPath, ['stop'], { stdio: 'ignore', timeout: 8000 });
  } catch {
    // Ignore stop errors during upgrade.
  }
  return wasRunning;
}

function replaceBinarySafely(extractedPath, binPath, isWin) {
  fs.mkdirSync(path.dirname(binPath), { recursive: true });
  if (isWin) {
    const oldBin = `${binPath}.old.exe`;
    fs.rmSync(oldBin, { force: true });
    if (fs.existsSync(binPath)) {
      try {
        fs.renameSync(binPath, oldBin);
      } catch {
        sleepSync(300);
        fs.renameSync(binPath, oldBin);
      }
    }
    fs.copyFileSync(extractedPath, binPath);
    try {
      fs.rmSync(oldBin, { force: true });
    } catch {
      // Best-effort cleanup of previous executable.
    }
    return;
  }
  const staged = `${binPath}.tmp.${process.pid}`;
  fs.copyFileSync(extractedPath, staged);
  fs.chmodSync(staged, 0o755);
  fs.renameSync(staged, binPath);
}

async function main() {
  const { goOS, goArch, isWin } = platformKey();
  const binPath = targetBinPath(isWin);
  const args = process.argv.slice(2);
  const effectiveArgs = args.length > 0 ? [...args] : ['install'];
  const forceDownload = process.env.NPUDASH_FORCE_DOWNLOAD === '1';
  const skipChecksum = process.env.NPUDASH_SKIP_CHECKSUM === '1';
  const isInstallCmd = effectiveArgs[0] === 'install';
  const skipBin = effectiveArgs.includes('--skip-bin');
  const shouldDownload = forceDownload || !fs.existsSync(binPath) || (isInstallCmd && !skipBin);

  if (shouldDownload) {
    const ext = isWin ? 'zip' : 'tar.gz';
    const asset = `npudash_${goOS}_${goArch}.${ext}`;
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'npudash-dl-'));
    try {
      const archivePath = path.join(tmpDir, asset);
      console.error(`Downloading ${asset} from ${RELEASE_BASE}...`);
      const archiveBuf = await fetchBuffer(`${RELEASE_BASE}/${asset}`);
      if (!skipChecksum) {
        const checksumBuf = await fetchBuffer(`${RELEASE_BASE}/checksums.txt`);
        verifyArchiveChecksum(archiveBuf, checksumBuf.toString('utf8'), asset);
      }
      fs.writeFileSync(archivePath, archiveBuf);
      extractArchive(archivePath, tmpDir, isWin);
      const extracted = path.join(tmpDir, isWin ? 'npudash.exe' : 'npudash');
      const wasRunning = probeAndStopDaemon(binPath);
      replaceBinarySafely(extracted, binPath, isWin);
      if (wasRunning && isInstallCmd && !effectiveArgs.includes('--start')) {
        effectiveArgs.push('--start');
      }
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  }

  const res = spawnSync(binPath, effectiveArgs, { stdio: 'inherit' });
  process.exit(res.status ?? 1);
}

main().catch((err) => {
  console.error(`npudash launcher error: ${err.message}`);
  process.exit(1);
});
