import { build } from 'esbuild';
import { cp, mkdir } from 'node:fs/promises';
const outdir = process.argv[2] || 'dist';
await mkdir(outdir, { recursive: true });
await build({
  entryPoints: ['src/main.tsx'],
  bundle: true,
  minify: true,
  sourcemap: true,
  outdir,
  target: 'es2022',
  jsx: 'automatic',
  define: { 'process.env.NODE_ENV': '"production"' },
});
await cp('index.html', outdir + '/index.html');
await cp('public', outdir, { recursive: true });
