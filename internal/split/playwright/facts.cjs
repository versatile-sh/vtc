'use strict';
const fs = require('fs');
const path = require('path');
const { pathToFileURL } = require('url');

class Facts {
  printsToStdio() {
    return false;
  }

  onBegin(config) {
    this.config = config;
    this.write({});
  }

  async onEnd() {
    if (this.config) this.write({ reporters: await ownReporters(this.config.configFile) });
  }

  write(more) {
    const projects = this.config.projects.map(p => ({
      name: p.name,
      dependencies: p.dependencies || [],
      teardown: p.teardown || '',
      baseURL: (p.use && p.use.baseURL) || '',
      storageState: p.use && typeof p.use.storageState === 'string' ? p.use.storageState : '',
    }));
    fs.writeFileSync(path.join(__dirname, 'facts.json'), JSON.stringify({ projects, ...more }));
  }
}

async function ownReporters(file) {
  if (!file) return [];
  let config;
  try {
    config = require(file);
  } catch (e) {
    config = await import(pathToFileURL(file).href);
  }
  while (config && config.default) config = config.default;
  const list = config && config.reporter;
  if (!list) return [];
  return typeof list === 'string' ? [list] : list.map(r => (Array.isArray(r) ? r[0] : r));
}

module.exports = Facts;
