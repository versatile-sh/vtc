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
  throw new Error('shinsoku: cannot find @jest/test-sequencer from the jest that runs this shard');
}

const loaded = loadBase();
const Base = loaded.default || loaded;

class ShinsokuSequencer extends Base {
  shard(tests, options) {
    const paths = [...new Set(tests.map((t) => t.path))];
    const out = execFileSync(
      process.env.SHINSOKU_JEST_EXE,
      ['jest', 'assign', process.env.SHINSOKU_JEST_REQUEST, `${options.shardIndex}/${options.shardCount}`],
      { input: JSON.stringify(paths), encoding: 'utf8', maxBuffer: 1 << 30, stdio: ['pipe', 'pipe', 'inherit'] },
    );
    const keep = new Set(JSON.parse(out));
    return tests.filter((t) => keep.has(t.path));
  }
}

module.exports = ShinsokuSequencer;
