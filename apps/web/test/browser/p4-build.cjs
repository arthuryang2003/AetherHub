const {copyFileSync, mkdirSync, readdirSync, statSync, symlinkSync, existsSync} = require('node:fs');
const {join} = require('node:path');
const {spawnSync} = require('node:child_process');

const {web, build} = require('./p4-paths.cjs');
const temp = join(build, 'tmp');
mkdirSync(temp, {recursive: true});
function copy(source, target) {
  if (statSync(source).isDirectory()) {
    mkdirSync(target, {recursive: true});
    for (const child of readdirSync(source)) copy(join(source, child), join(target, child));
  } else copyFileSync(source, target);
}
for (const path of ['app', 'public', 'next.config.mjs', 'proxy.ts', 'tsconfig.json', 'package.json',
  'package-lock.json', 'postcss.config.cjs', 'tailwind.config.cjs']) {
  copy(join(web, path), join(build, path));
}
if (!existsSync(join(build, 'node_modules'))) symlinkSync(join(web, 'node_modules'), join(build, 'node_modules'), 'junction');
const environment = {
  ...process.env,
  CORE_URL: 'http://127.0.0.1:57241', NEXT_PUBLIC_AUTH_MODE: 'email-cookie', NEXT_PUBLIC_PUBLIC_BEARER: '0',
  NEXT_PUBLIC_DISABLE_STUDIO: '1', NEXT_TELEMETRY_DISABLED: '1', AETHER_WEB_DIST_DIR: '.next',
  TEMP: temp, TMP: temp, TMPDIR: temp,
};
const next = join(build, 'node_modules', 'next', 'dist', 'bin', 'next');
const result = spawnSync(process.execPath, [next, 'build', '--webpack'], {cwd: build, env: environment, stdio: 'inherit'});
if (result.error) throw result.error;
process.exitCode = result.status ?? 1;
