#!/usr/bin/env node
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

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

async function downloadFile(url, dest) {
  const headers = { 'User-Agent': 'npudash-launcher/2.0.0' };
  if (process.env.GITHUB_TOKEN) {
    headers.Authorization = `Bearer ${process.env.GITHUB_TOKEN}`;
  }
  const res = await fetch(url, { headers, redirect: 'follow' });
  if (!res.ok) {
    throw new Error(
      `Download failed (${res.status}) from ${url}. ` +
        `Ensure GitHub Releases exist for ${REPO}, set NPUDASH_RELEASE_BASE / NPUDASH_REPO, or build locally from source.`,
    );
  }
  const buf = Buffer.from(await res.arrayBuffer());
  fs.writeFileSync(dest, buf);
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

async function main() {
  const { goOS, goArch, isWin } = platformKey();
  const binPath = targetBinPath(isWin);
  const args = process.argv.slice(2);
  const effectiveArgs = args.length > 0 ? args : ['install'];
  const forceDownload = process.env.NPUDASH_FORCE_DOWNLOAD === '1';

  if (forceDownload || !fs.existsSync(binPath)) {
    const ext = isWin ? 'zip' : 'tar.gz';
    const asset = `npudash_${goOS}_${goArch}.${ext}`;
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'npudash-dl-'));
    try {
      const archivePath = path.join(tmpDir, asset);
      console.error(`Downloading ${asset} from ${RELEASE_BASE}...`);
      await downloadFile(`${RELEASE_BASE}/${asset}`, archivePath);
      extractArchive(archivePath, tmpDir, isWin);
      const extracted = path.join(tmpDir, isWin ? 'npudash.exe' : 'npudash');
      fs.mkdirSync(path.dirname(binPath), { recursive: true });
      fs.copyFileSync(extracted, binPath);
      if (!isWin) fs.chmodSync(binPath, 0o755);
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
