import { execFileSync } from 'node:child_process';
import { cpSync, existsSync, mkdirSync, mkdtempSync, renameSync, rmSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { fileURLToPath } from 'node:url';

if (process.platform !== 'darwin')
  throw new Error('Building Relay.app requires macOS and the Xcode command line tools.');
const root = fileURLToPath(new URL('../', import.meta.url));
const build = resolve(root, 'desktop/build');
mkdirSync(build, { recursive: true });
const tmp = mkdtempSync(join(build, '.stage-'));
const app = join(tmp, 'Relay.app');
const output = join(build, 'Relay.app');
const mac = join(app, 'Contents/MacOS');
const resources = join(app, 'Contents/Resources');
const minimumOS = '13.0';
const run = (command, args, cwd = root) =>
  execFileSync(command, args, {
    cwd,
    stdio: 'inherit',
    env: {
      ...process.env,
      MACOSX_DEPLOYMENT_TARGET: minimumOS,
      // Include the target in Go's build cache key for native SQLite objects.
      CGO_CFLAGS: `${process.env.CGO_CFLAGS || '-O2 -g'} -mmacosx-version-min=${minimumOS}`,
    },
  });
try {
  mkdirSync(mac, { recursive: true });
  mkdirSync(resources, { recursive: true });
  cpSync(join(root, 'desktop/Info.plist'), join(app, 'Contents/Info.plist'));
  cpSync(join(root, 'desktop/Relay.icns'), join(resources, 'Relay.icns'));
  run('plutil', ['-lint', join(app, 'Contents/Info.plist')]);
  run('pnpm', ['--dir', 'web', 'run', 'check']);
  run(process.execPath, ['scripts/build.mjs', join(resources, 'web')], resolve(root, 'web'));
  run('go', [
    '-C',
    'go',
    'build',
    '-trimpath',
    '-o',
    join(resources, 'relay-go'),
    './cmd/relay-go',
  ]);
  run('go', [
    '-C',
    'go',
    'build',
    '-trimpath',
    '-o',
    join(mac, 'relay-desktop'),
    './cmd/relay-desktop',
  ]);
  run('xcrun', [
    'swiftc',
    '-O',
    '-target',
    (process.arch === 'arm64' ? 'arm64' : 'x86_64') + '-apple-macosx' + minimumOS,
    'desktop/RelayWindow.swift',
    '-o',
    join(mac, 'RelayWindow'),
  ]);
  for (const path of [join(mac, 'RelayWindow'), join(resources, 'relay-go'), app])
    run('codesign', ['--force', '--sign', '-', path]);
  run('codesign', ['--verify', '--deep', '--strict', app]);
  const previous = join(tmp, 'previous.app');
  if (existsSync(output)) renameSync(output, previous);
  try {
    renameSync(app, output);
  } catch (e) {
    if (existsSync(previous)) renameSync(previous, output);
    throw e;
  }
  console.log('Built desktop/build/Relay.app');
} finally {
  rmSync(tmp, { recursive: true, force: true });
}
