'use strict';
const fs = require('fs');
const path = require('path');

class Facts {
  printsToStdio() {
    return false;
  }

  onBegin(config) {
    const projects = config.projects.map(p => ({
      name: p.name,
      dependencies: p.dependencies || [],
      teardown: p.teardown || '',
      baseURL: (p.use && p.use.baseURL) || '',
      storageState: p.use && typeof p.use.storageState === 'string' ? p.use.storageState : '',
    }));
    fs.writeFileSync(path.join(__dirname, 'facts.json'), JSON.stringify(projects));
  }
}

module.exports = Facts;
