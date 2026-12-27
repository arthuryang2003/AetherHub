const {join} = require('node:path');

const web = join(__dirname, '..', '..');
const run = process.env.AETHER_P4_RUN;
if (run && !/^[a-z0-9-]{1,40}$/.test(run)) throw new Error('Invalid AETHER_P4_RUN');
const build = join(web, '.next-p4-web' + (run ? '-' + run : ''));
module.exports = {web, build, evidence: build + '-evidence'};
