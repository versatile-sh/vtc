import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

export const work = fileURLToPath(new URL('.work/', import.meta.url));
const repo = fileURLToPath(new URL('../../../../', import.meta.url));

export default function setup() {
  mkdirSync(work, { recursive: true });
  const seed = mkdtempSync(join(work, 'seed-'));
  console.log(`E2E fixture workspace: ${seed}`);

  const run = (command, args) => execFileSync(command, args, {
    cwd: repo,
    stdio: 'inherit',
    timeout: 300_000,
  });

  const { VTC_E2E_VTC, VTC_E2E_PROJECT } = process.env;
  const binary = VTC_E2E_VTC ? resolve(VTC_E2E_VTC) : join(seed, 'vtc');
  const project = VTC_E2E_PROJECT ? resolve(VTC_E2E_PROJECT) : join(seed, 'demo');
  if (!VTC_E2E_VTC) run('go', ['build', '-o', binary, './cmd/vtc']);
  if (!VTC_E2E_PROJECT) run('go', ['run', './internal/sim/cmd/vtcsim', 'build', 'demo', '--out', project, '--vtc', binary]);

  process.env.VTC_E2E_SEED = seed;
  process.env.VTC_E2E_VTC = binary;
  process.env.VTC_E2E_PROJECT = project;
  return () => {
    if (!existsSync(join(seed, 'failed'))) rmSync(seed, { recursive: true, force: true });
  };
}
