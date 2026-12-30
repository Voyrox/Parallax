import { execFileSync } from 'node:child_process';
import { copyFileSync } from 'node:fs';

execFileSync(process.execPath, ['./node_modules/typescript/bin/tsc', '-p', 'tsconfig.json'], { stdio: 'inherit' });
copyFileSync('../../LICENSE', 'dist/LICENSE');
