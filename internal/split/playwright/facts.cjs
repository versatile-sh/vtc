'use strict';
const fs = require('node:fs');
const path = require('node:path');
const { pathToFileURL } = require('node:url');

class Facts {
  printsToStdio() {
    return false;
  }

  onBegin(config, suite) {
    this.config = config;
    Object.assign(this, treeOf(config.rootDir, suite));
    this.write({});
  }

  async onEnd() {
    if (!this.config) return;
    const own = await ownReporters(this.config.configFile);
    this.write({ reporters: own.map(([name]) => name), reports: reportsOf(this.config.configFile, own) });
  }

  write(more) {
    const projects = this.config.projects.map(p => ({
      name: p.name,
      dependencies: p.dependencies || [],
      teardown: p.teardown || '',
      baseURL: (p.use && p.use.baseURL) || '',
      storageState: p.use && typeof p.use.storageState === 'string' ? p.use.storageState : '',
    }));
    fs.writeFileSync(path.join(__dirname, 'facts.json'), JSON.stringify({ projects, focus: this.focus, apart: this.apart, ...more }));
  }
}

function treeOf(root, suite) {
  const tests = {};
  const apart = {};
  let marked = false;
  const at = l => `${path.relative(root, l.file).split(path.sep).join('/')}:${l.line}`;
  const visit = (parent, titles, way) => {
    const suites = parent.suites || [];
    [...suites, ...(parent.tests || [])].forEach((entry, i) => {
      const only = entry._only && entry.location ? at(entry.location) : '';
      if (only) marked = true;
      const node = `${way.length ? way[way.length - 1].node : ''}/${i}`;
      const here = [...way, { node, only, mode: entry._parallelMode }];
      if (i < suites.length) visit(entry, entry.type === 'describe' && entry.title ? [...titles, oneLine(entry.title)] : titles, here);
      else {
        const id = [projectOf(entry), at(entry.location), ...titles, oneLine(entry.title)].join(' \u203a ');
        tests[id] = here.map(({ node, only }) => ({ node, only }));
        const inOrder = here.find(n => n.mode === 'serial' || n.mode === 'default');
        if (here.some(n => n.mode === 'parallel')) apart[id] = inOrder ? inOrder.node : '';
      }
    });
  };
  if (suite) visit(suite, [], []);
  return { focus: marked ? tests : undefined, apart };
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
  return typeof list === 'string' ? [[list]] : list.map(r => (Array.isArray(r) ? r : [r]));
}

function setPath(name) {
  const value = process.env['VTC_LISTED_' + name] || process.env[name];
  return value && path.resolve(value);
}

function reportsOf(file, own) {
  const dir = file ? path.dirname(file) : process.cwd();
  const reports = [];
  for (const [name, options = {}] of own) {
    if (name === 'html') {
      const folder = setPath('PLAYWRIGHT_HTML_OUTPUT_DIR') || setPath('PLAYWRIGHT_HTML_REPORT') || path.resolve(options.outputFolder ? dir : packageOf(dir), options.outputFolder || 'playwright-report');
      reports.push({ name, path: path.join(folder, 'index.html') });
    }
    if (name !== 'junit' && name !== 'json') continue;
    const key = `PLAYWRIGHT_${name.toUpperCase()}_OUTPUT_`;
    let to = setPath(key + 'FILE') || (options.outputFile && path.resolve(dir, options.outputFile));
    const named = process.env['VTC_LISTED_' + key + 'NAME'] || process.env[key + 'NAME'];
    if (!to && named) to = path.resolve(setPath(key + 'DIR') || dir, named);
    if (to) reports.push({ name, path: to });
  }
  return reports;
}

function packageOf(dir) {
  for (let d = dir; ; d = path.dirname(d)) {
    if (fs.existsSync(path.join(d, 'package.json'))) return d;
    if (d === path.dirname(d)) return process.cwd();
  }
}

module.exports = Facts;
