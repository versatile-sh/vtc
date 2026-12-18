'use strict';
const fs = require('fs');
const path = require('path');
const { pathToFileURL } = require('url');

class Facts {
  printsToStdio() {
    return false;
  }

  onBegin(config, suite) {
    this.config = config;
    this.focus = focusOf(config.rootDir, suite);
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
    fs.writeFileSync(path.join(__dirname, 'facts.json'), JSON.stringify({ projects, focus: this.focus, ...more }));
  }
}

function focusOf(root, suite) {
  const tests = {};
  let marked = false;
  const at = l => `${path.relative(root, l.file).split(path.sep).join('/')}:${l.line}`;
  const visit = (parent, titles, way) => {
    const suites = parent.suites || [];
    [...suites, ...(parent.tests || [])].forEach((entry, i) => {
      const only = entry._only && entry.location ? at(entry.location) : '';
      if (only) marked = true;
      const here = [...way, { node: `${way.length ? way[way.length - 1].node : ''}/${i}`, only }];
      if (i < suites.length) visit(entry, entry.type === 'describe' && entry.title ? [...titles, oneLine(entry.title)] : titles, here);
      else tests[[projectOf(entry), at(entry.location), ...titles, oneLine(entry.title)].join(' \u203a ')] = here;
    });
  };
  if (suite) visit(suite, [], []);
  return marked ? tests : undefined;
}

function oneLine(title) {
  return title.replace(/\r/g, '\\r').replace(/\n/g, '\\n');
}

function projectOf(test) {
  return test.titlePath()[1] || '';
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
