'use strict';

const { execFileSync } = require('child_process');
const { createRequire } = require('module');
const path = require('path');

function loadBase() {
  const starts = [];
  if (require.main && require.main.filename) {
    starts.push(require.main.filename);
  }
  starts.push(path.join(process.cwd(), 'index.js'));
  const chain = ['jest-cli', '@jest/core', 'jest-config'];
  for (const start of starts) {
    let req = createRequire(start);
    for (let i = 0; ; i++) {
      try {
        return req('@jest/test-sequencer');
      } catch (err) {
        if (i >= chain.length) {
          break;
        }
      }
      try {
        req = createRequire(req.resolve(chain[i]));
      } catch (err) {
        break;
      }
    }
  }
  throw new Error('vtc: cannot find @jest/test-sequencer from the jest that runs this shard');
}

const loaded = loadBase();
const Base = loaded.default || loaded;

function jestVersion() {
  const names = ['jest/package.json', 'jest-cli/package.json', '@jest/core/package.json'];
  const start = require.main && require.main.filename ? require.main.filename : path.join(process.cwd(), 'index.js');
  const req = createRequire(start);
  for (const name of names) {
    try {
      return req(name).version || '';
    } catch (err) {
      continue;
    }
  }
  return '';
}

function listing(tests, globalConfig) {
  const configs = new Map();
  for (const t of tests) {
    const config = t.context && t.context.config;
    if (config && !configs.has(config.id)) {
      configs.set(config.id, config);
    }
  }
  return {
    paths: tests.map((t) => t.path),
    configs: [...configs.values()],
    global: globalConfig,
    loaded: Object.keys(require.cache).filter((p) => !p.split(path.sep).includes('node_modules') && p !== __filename),
    bail: Number(globalConfig.bail) || 0,
    version: jestVersion(),
    node: process.version,
    arch: process.arch,
  };
}

class VtcSequencer extends Base {
  constructor(options) {
    super(options);
    this.vtcGlobal = (options && options.globalConfig) || {};
  }

  shard(tests, options) {
    const out = execFileSync(
      process.env.VTC_JEST_EXE,
      ['jest', 'assign', process.env.VTC_JEST_REQUEST, `${options.shardIndex}/${options.shardCount}`],
      { input: JSON.stringify(listing(tests, this.vtcGlobal)), encoding: 'utf8', maxBuffer: 1 << 30, stdio: ['pipe', 'pipe', 'inherit'] },
    );
    const keep = new Set(JSON.parse(out));
    return tests.filter((t) => keep.has(t.path));
  }
}

module.exports = VtcSequencer;
