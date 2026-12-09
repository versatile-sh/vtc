const { format } = require('../../../packages/shared/src/price');

const line = (label, cents) => `${label}: ${format(cents)}`;

module.exports = { line };
